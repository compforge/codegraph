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

// Graph is a read-only publication with a lazily materialized query index.
// Every constructor returns a fixed snapshot of nodes and relations.
// +spec=Node and Relation values are the sole code-fact source for graph consumers; derived views never read extraction artifacts.
type Graph struct {
	levels         graphLevels
	nodes          map[string]pkg.Node
	relations      emission.EdgeTable // Excludes located_in, held by parents.
	parents        map[string]string
	report         analysis.GraphReport
	limits         graphstore.Limits
	timeout        time.Duration
	storeMu        sync.Mutex
	store          *queryIndex
	namespaceMu    sync.Mutex
	namespaceIndex *namespaceIndex
}

func (g *Graph) Snapshot() string { return g.report.Snapshot }

// Nodes returns independent values in source-ID order.
func (g *Graph) Nodes() []pkg.Node {
	out := make([]pkg.Node, 0, len(g.nodes))
	for _, n := range g.nodes {
		out = append(out, cloneNode(n))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// +spec=Reconstruct physical facts from the published endpoints alone.
// The returned proof is owned by the caller.
// +link=component://docs/resource.md#关系存储
func (g *Graph) locatedIn(child, parent string) pkg.Relation {
	basis := "document_path"
	if g.nodes[parent].Kind == pkg.DocumentNodeKind {
		basis = "declaration_location"
	}
	return pkg.Relation{
		ID: identity.ContainmentKey{Child: child, Parent: parent}.ID(), Source: child, Target: parent,
		Kind: pkg.LocatedIn, Confidence: pkg.Exact, Evidence: []pkg.Evidence{{Basis: basis, Confidence: pkg.Exact}},
	}
}

func (g *Graph) Relations() []pkg.Relation {
	out := make([]pkg.Relation, 0, len(g.relations)+len(g.parents))
	for child, parent := range g.parents {
		out = append(out, g.locatedIn(child, parent))
	}
	for id, edge := range g.relations {
		out = append(out, cloneRelation(edge.Relation(id)))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (g *Graph) Report() analysis.GraphReport {
	return g.report.Clone()
}

// Find returns declaration nodes in source order. An empty kind matches every
// declaration kind; an empty qualifiedName matches every name. Source uses,
// Documents and organizations without a single Location are excluded. Follow declares from a
// Document to find its package/module contributions.
// The returned nodes are detached values and can be safely modified.
func (g *Graph) Find(path string, kind pkg.NodeKind, qualifiedName string) []pkg.Node {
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
func (g *Graph) Node(id string) (pkg.Node, bool) {
	node, ok := g.nodes[id]
	if !ok {
		return pkg.Node{}, false
	}
	return cloneNode(node), true
}

// RelationsFrom and RelationsTo expose bounded adjacency without requiring a
// consumer to parse Cypher. Uses matches all direct dependencies, preserving
// their concrete kinds. An empty filter returns all relations.
func (g *Graph) RelationsFrom(id string, kinds ...pkg.RelationKind) []pkg.Relation {
	return g.adjacent(id, false, kinds...)
}

func (g *Graph) RelationsTo(id string, kinds ...pkg.RelationKind) []pkg.Relation {
	return g.adjacent(id, true, kinds...)
}

func matchesRelation(k pkg.RelationKind, kinds []pkg.RelationKind) bool {
	return len(kinds) == 0 || slices.Contains(kinds, k) || k.IsUse() && slices.Contains(kinds, pkg.Uses)
}

func (g *Graph) adjacent(id string, incoming bool, kinds ...pkg.RelationKind) []pkg.Relation {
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
		nodes: out.Nodes, relations: out.Relations, parents: out.Parents, report: report,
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

// Diagnostics borrows the immutable publication for scheduling. The public
// Report method returns a detached copy instead.
func Diagnostics(g *Graph) []pkg.Diagnostic { return g.report.Diagnostics }

// DirectoryID identifies a directory by its snapshot-relative path. "." is root.
func DirectoryID(path string) string { return identity.DirectoryKey(path).ID() }

// DocumentID identifies a document node by its snapshot-relative logical path.
func DocumentID(name string) string { return identity.DocumentKey(name).ID() }
