// Package graph publishes read-only symbol, document and directory views of emitted facts.
package graph

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Facts shares the immutable publication tables without retaining the
// analysis report or lazy query indexes. Its zero value is an empty graph.
type Facts struct {
	levels    graphLevels
	nodes     map[string]pkg.Node
	relations emission.EdgeTable // Excludes located_in, held by parents.
	parents   map[string]string
}

// Embed privately so callers cannot replace the tables under a query index.
type facts = Facts

// Facts returns a read-only handle for consumers that keep their own report.
func (g *Graph) Facts() Facts { return g.facts }

// Graph is a read-only publication with a lazily materialized query index.
// Every constructor returns a fixed snapshot of nodes and relations.
// +spec=Node and Relation values are the sole code-fact source for graph consumers; derived views never read extraction artifacts.
type Graph struct {
	facts
	report         analysis.GraphReport
	limits         graphstore.Limits
	timeout        time.Duration
	cypherMu       sync.Mutex
	cypherIndex    *queryIndex
	namespaceMu    sync.Mutex
	namespaceIndex *namespaceIndex
}

func (g *Graph) Snapshot() string { return g.report.Snapshot }

// Nodes returns independent values in source-ID order.
func (g Facts) Nodes() []pkg.Node {
	return slices.AppendSeq(make([]pkg.Node, 0, len(g.nodes)), g.View().Nodes())
}

// +spec=Reconstruct physical facts from the published endpoints alone.
// The returned proof is owned by the caller.
// +link=component://docs/resource.md#关系存储
func (g Facts) locatedIn(child, parent string) pkg.Relation {
	return g.containment(identity.ContainmentKey{Child: child, Parent: parent}.ID(), child, parent)
}

func (g Facts) containment(id, child, parent string) pkg.Relation {
	basis := "document_path"
	if g.nodes[parent].Kind == pkg.DocumentNodeKind {
		basis = "declaration_location"
	}
	return pkg.Relation{
		ID: id, Source: child, Target: parent,
		Kind: pkg.LocatedIn, Confidence: pkg.Exact, Evidence: []pkg.Evidence{{Basis: basis, Confidence: pkg.Exact}},
	}
}

func (g Facts) Relations() []pkg.Relation {
	return slices.AppendSeq(make([]pkg.Relation, 0, len(g.relations)+len(g.parents)), g.View().Relations())
}

func (g *Graph) Report() analysis.GraphReport {
	return g.report.Clone()
}

// Find returns declaration nodes in source order. An empty kind matches every
// declaration kind; an empty qualifiedName matches every name. Source uses,
// Documents and organizations without a single Location are excluded. Follow declares from a
// Document to find its package/module contributions.
// The returned nodes are detached values and can be safely modified.
func (g Facts) Find(path string, kind pkg.NodeKind, qualifiedName string) []pkg.Node {
	out := make([]pkg.Node, 0)
	for _, node := range g.nodes {
		if !node.IsSymbol() || node.Location.Path != path {
			continue
		}
		if kind != "" && node.Kind != kind {
			continue
		}
		if qualifiedName != "" && node.QualifiedName != qualifiedName {
			continue
		}
		out = append(out, cloneNode(node))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Location.StartByte != out[j].Location.StartByte {
			return out[i].Location.StartByte < out[j].Location.StartByte
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Node returns a detached node by its source identity.
func (g Facts) Node(id string) (pkg.Node, bool) {
	node, ok := g.nodes[id]
	if !ok {
		return pkg.Node{}, false
	}
	return cloneNode(node), true
}

// RelationsFrom and RelationsTo expose bounded adjacency without requiring a
// consumer to parse Cypher. Uses matches all direct dependencies, preserving
// their concrete kinds. An empty filter returns all relations.
func (g Facts) RelationsFrom(id string, kinds ...pkg.RelationKind) []pkg.Relation {
	return g.adjacent(id, false, kinds...)
}

func (g Facts) RelationsTo(id string, kinds ...pkg.RelationKind) []pkg.Relation {
	return g.adjacent(id, true, kinds...)
}

func matchesRelation(k pkg.RelationKind, kinds []pkg.RelationKind) bool {
	return len(kinds) == 0 || slices.Contains(kinds, k) || k.IsUse() && slices.Contains(kinds, pkg.Uses)
}

func (g Facts) adjacent(id string, incoming bool, kinds ...pkg.RelationKind) []pkg.Relation {
	var relations []pkg.Relation
	if matchesRelation(pkg.LocatedIn, kinds) {
		if incoming {
			for child, parent := range g.parents {
				if parent == id {
					relations = append(relations, g.locatedIn(child, parent))
				}
			}
		} else if parent, ok := g.parents[id]; ok {
			relations = append(relations, g.locatedIn(id, parent))
		}
	}
	if len(kinds) != 1 || kinds[0] != pkg.LocatedIn {
		for edgeID, relation := range g.relations {
			if incoming && relation.Target != id || !incoming && relation.Source != id {
				continue
			}
			if !matchesRelation(relation.Kind, kinds) {
				continue
			}
			relations = append(relations, cloneRelation(relation.Relation(edgeID)))
		}
	}
	sort.Slice(relations, func(i, j int) bool {
		if relations[i].Location.Path != relations[j].Location.Path {
			return relations[i].Location.Path < relations[j].Location.Path
		}
		if relations[i].Location.StartByte != relations[j].Location.StartByte {
			return relations[i].Location.StartByte < relations[j].Location.StartByte
		}
		return relations[i].ID < relations[j].ID
	})
	return relations
}

// QueryOptions limits read-only operations after publication.
type QueryOptions struct {
	Limits  graphstore.Limits
	Timeout time.Duration
}

// New takes ownership of the emitted tables and report. The optional start
// time includes emission and index construction in the publication duration.
// +link=component://docs/backend/graph.md
func New(ctx context.Context, out emission.Output, report analysis.GraphReport, query QueryOptions, started time.Time) (*Graph, error) {
	g := &Graph{
		facts: Facts{nodes: out.Nodes, relations: out.Relations, parents: out.Parents}, report: report,
		limits: query.Limits, timeout: query.Timeout,
	}
	if err := g.buildLevels(ctx); err != nil {
		return nil, err
	}
	if !started.IsZero() {
		g.report.Publication.Duration = time.Since(started)
	}
	return g, nil
}

// Sizes returns the previous compiler and emission table sizes for allocation
// hints. Physical containment is stored separately from the edge table.
func Sizes(g *Graph) (analysisRelations, nodes, edges int) {
	return g.report.Analysis.Relations, len(g.nodes), len(g.relations)
}

// DirectoryID identifies a directory by its snapshot-relative path. "." is root.
func DirectoryID(path string) string { return identity.DirectoryKey(path).ID() }

// DocumentID identifies a document node by its snapshot-relative logical path.
func DocumentID(name string) string { return identity.DocumentKey(name).ID() }
