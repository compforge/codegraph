package codegraph

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Graph is a read-only publication with a lazily materialized query index.
// Every constructor returns a fixed snapshot of nodes and relations.
// +spec=Node and Relation values are the sole code-fact source for graph consumers; derived views never read extraction artifacts.
type Graph struct {
	snapshot       string
	levels         graphLevels
	nodes          map[string]Node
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

func (g *Graph) Snapshot() string { return g.snapshot }

// Nodes returns independent values in source-ID order.
func (g *Graph) Nodes() []Node {
	out := make([]Node, 0, len(g.nodes))
	for _, n := range g.nodes {
		out = append(out, cloneNode(n))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// +spec=Reconstruct physical facts from the published endpoints alone.
// The returned proof is owned by the caller.
// +link=component://docs/resource.md#关系存储
func (g *Graph) locatedIn(child, parent string) Relation {
	basis := "document_path"
	if g.nodes[parent].Kind == DocumentNodeKind {
		basis = "declaration_location"
	}
	return Relation{
		ID: identity.ContainmentKey{Child: child, Parent: parent}.ID(), Source: child, Target: parent,
		Kind: LocatedIn, Confidence: Exact, Evidence: []Evidence{{Basis: basis, Confidence: Exact}},
	}
}

func (g *Graph) Relations() []Relation {
	out := make([]Relation, 0, len(g.relations)+len(g.parents))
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
	return cloneReport(g.report)
}

// Find returns declaration nodes in source order. An empty kind matches every
// declaration kind; an empty qualifiedName matches every name. Source uses,
// Documents and organizations without a single Location are excluded. Follow declares from a
// Document to find its package/module contributions.
// The returned nodes are detached values and can be safely modified.
func (g *Graph) Find(path string, kind NodeKind, qualifiedName string) []Node {
	out := make([]Node, 0)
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
func (g *Graph) Node(id string) (Node, bool) {
	node, ok := g.nodes[id]
	if !ok {
		return Node{}, false
	}
	return cloneNode(node), true
}

// RelationsFrom and RelationsTo expose bounded adjacency without requiring a
// consumer to parse Cypher. Uses matches all direct dependencies, preserving
// their concrete kinds. An empty filter returns all relations.
func (g *Graph) RelationsFrom(id string, kinds ...RelationKind) []Relation {
	return g.adjacent(id, false, kinds...)
}

func (g *Graph) RelationsTo(id string, kinds ...RelationKind) []Relation {
	return g.adjacent(id, true, kinds...)
}

func matchesRelation(k RelationKind, kinds []RelationKind) bool {
	return len(kinds) == 0 || slices.Contains(kinds, k) || k.IsUse() && slices.Contains(kinds, Uses)
}

func (g *Graph) adjacent(id string, incoming bool, kinds ...RelationKind) []Relation {
	var relations []Relation
	if matchesRelation(LocatedIn, kinds) {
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
	if len(kinds) != 1 || kinds[0] != LocatedIn {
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

// Query runs read-only Cypher across source facts and aggregated document
// and directory dependencies. Use sourceRelationIds to recover the original facts.
// It returns detached Go values: Node, Relation, Path, scalar values,
// []any and map[string]any. Integer scalars are int64. No partial rows are
// returned when execution fails. Variable paths require explicit upper bounds.
// +rule=`Query entities must use source identities; Cypher id(n) is opaque and not portable between batches`
func (g *Graph) Query(ctx context.Context, q string, params map[string]any) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	// Serialize index construction only. Failed/canceled materialization leaves
	// no index, so a later query can retry against the same immutable snapshot.
	g.storeMu.Lock()
	if g.store == nil {
		store, err := g.materialize(ctx)
		if err != nil {
			g.storeMu.Unlock()
			return nil, err
		}
		g.store = store
	}
	store := g.store
	g.storeMu.Unlock()
	rows, err := store.Query(ctx, q, params)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		for k, v := range row {
			x, err := g.project(v)
			if err != nil {
				return nil, err
			}
			row[k] = x
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func (g *Graph) project(v any) (any, error) {
	switch v := v.(type) {
	case graphstore.Entity:
		if v.Relation {
			if edge, ok := g.relations[v.ID]; ok {
				return cloneRelation(edge.Relation(v.ID)), nil
			}
			if child, ok := g.store.locationSources[v.ID]; ok {
				return g.locatedIn(child, g.parents[child]), nil
			}
			r, ok := g.store.dependencies[v.ID]
			if !ok {
				return nil, fmt.Errorf("unknown relation %s", v.ID)
			}
			return cloneRelation(r), nil
		}
		n, ok := g.nodes[v.ID]
		if !ok {
			return nil, fmt.Errorf("unknown node %s", v.ID)
		}
		return cloneNode(n), nil
	case graphstore.Path:
		p := Path{}
		for _, n := range v.Nodes {
			x, err := g.project(n)
			if err != nil {
				return nil, err
			}
			p.Nodes = append(p.Nodes, x.(Node))
		}
		for _, r := range v.Relations {
			x, err := g.project(r)
			if err != nil {
				return nil, err
			}
			p.Relations = append(p.Relations, x.(Relation))
		}
		return p, nil
	case []any:
		for i, x := range v {
			p, err := g.project(x)
			if err != nil {
				return nil, err
			}
			v[i] = p
		}
		return v, nil
	case map[string]any:
		for k, x := range v {
			p, err := g.project(x)
			if err != nil {
				return nil, err
			}
			v[k] = p
		}
		return v, nil
	default:
		return v, nil
	}
}

func (g *Graph) materialize(ctx context.Context) (*queryIndex, error) {
	s := &queryIndex{Store: graphstore.New(g.limits), dependencies: make(map[string]Relation), locationSources: make(map[string]string, len(g.parents))}
	for _, n := range g.nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		props := map[string]any{"id": n.ID, "kind": string(n.Kind), "name": n.Name, "qualifiedName": n.QualifiedName, "language": n.Language, "snapshot": g.snapshot, "entrypoint": n.Entrypoint}
		if level, kind := g.levels.nodeKind(n.ID); level != "" {
			props["level"], props["levelKind"] = level, kind
		}
		if n.Kind.IsOccurrence() {
			props["receiver"] = n.Receiver
			props["referenceKind"] = string(n.ReferenceKind)
		}
		if n.Resource != nil {
			props["resourcePath"] = n.Resource.Path
			props["resourceExpression"] = n.Resource.Expression
		}
		if n.Binding != nil {
			props["specifier"] = n.Binding.Specifier
			props["importedName"] = n.Binding.ImportedName
			props["localName"] = n.Binding.LocalName
			props["exportedName"] = n.Binding.ExportedName
			props["form"] = n.Binding.Form
			props["typeOnly"] = n.Binding.TypeOnly
		}
		if n.Kind == DocumentNodeKind || n.Kind == DirectoryNodeKind {
			props["path"] = n.Path
			tags := make([]string, len(n.Tags))
			for i, tag := range n.Tags {
				tags[i] = string(tag)
			}
			props["tags"] = tags
		}
		if m := n.Manifest; m != nil {
			props["manifestFormat"], props["manifestName"], props["manifestVersion"] = m.Format, m.Name, m.Version
			props["manifestProject"], props["manifestBuildSystem"], props["manifestWorkspace"] = m.Project, m.BuildSystem, m.Workspace
			for key, loc := range map[string]*Location{"manifestName": m.NameLocation, "manifestVersion": m.VersionLocation} {
				if loc != nil {
					props[key+"StartByte"], props[key+"EndByte"] = loc.StartByte, loc.EndByte
					props[key+"Line"], props[key+"Column"] = loc.Line, loc.Column
					props[key+"EndLine"], props[key+"EndColumn"] = loc.EndLine, loc.EndColumn
				}
			}
		}
		if n.Symlink != "" {
			props["symlink"] = n.Symlink
		}
		if n.Gitlink != "" {
			props["gitlink"] = n.Gitlink
		}
		if n.Location != nil {
			props["path"], props["line"], props["column"] = n.Location.Path, n.Location.Line, n.Location.Column
			props["startByte"], props["endByte"] = n.Location.StartByte, n.Location.EndByte
			props["endLine"], props["endColumn"] = n.Location.EndLine, n.Location.EndColumn
		}
		if loc := n.SignatureLocation; loc != nil {
			props["signature"] = n.Signature
			props["signatureStartByte"], props["signatureEndByte"] = loc.StartByte, loc.EndByte
			props["signatureLine"], props["signatureColumn"] = loc.Line, loc.Column
			props["signatureEndLine"], props["signatureEndColumn"] = loc.EndLine, loc.EndColumn
		}
		if loc := n.NameLocation; loc != nil {
			props["nameStartByte"], props["nameEndByte"] = loc.StartByte, loc.EndByte
			props["nameLine"], props["nameColumn"] = loc.Line, loc.Column
			props["nameEndLine"], props["nameEndColumn"] = loc.EndLine, loc.EndColumn
		}
		kinds := []string{}
		seen := map[MarkerKind]bool{}
		for _, kind := range []MarkerKind{Spec, Case, Rule, Link, Doc} {
			props[string(kind)] = []string{}
		}
		for _, m := range n.Markers {
			if !seen[m.Kind] {
				kinds = append(kinds, string(m.Kind))
				seen[m.Kind] = true
			}
			key := string(m.Kind)
			props[key] = append(props[key].([]string), m.Text)
		}
		props["markers"] = kinds
		encoded, err := json.Marshal(n.Markers)
		if err != nil {
			return nil, err
		}
		props["markerData"] = string(encoded)
		documentation := make([]string, 0, len(n.Documentation))
		for _, doc := range n.Documentation {
			documentation = append(documentation, doc.Text)
		}
		props["documentation"] = documentation
		encoded, err = json.Marshal(n.Documentation)
		if err != nil {
			return nil, err
		}
		props["documentationData"] = string(encoded)
		if err := s.AddNode(n.ID, string(n.Kind), props); err != nil {
			return nil, err
		}
	}
	add := func(r Relation) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		props := map[string]any{"id": r.ID, "kind": string(r.Kind), "source": r.Source, "target": r.Target, "confidence": string(r.Confidence), "bases": evidenceBases(r), "evidenceData": evidenceJSON(r), "path": r.Location.Path, "line": r.Location.Line, "column": r.Location.Column, "startByte": r.Location.StartByte, "endByte": r.Location.EndByte}
		if r.Kind.IsUse() {
			props["uses"] = true
		}
		if level := g.levels.relationLevel(r); level != "" {
			props["level"] = level
		}
		return s.AddEdge(r.Source, r.Target, string(r.Kind), props)
	}
	for id, edge := range g.relations {
		if err := add(edge.Relation(id)); err != nil {
			return nil, err
		}
	}
	for child, parent := range g.parents {
		r := g.locatedIn(child, parent)
		if err := add(r); err != nil {
			return nil, err
		}
		s.locationSources[r.ID] = child
	}
	if err := indexDependencies(ctx, s, g.levels.documents, g.relations, "document"); err != nil {
		return nil, err
	}
	if err := indexDependencies(ctx, s, g.levels.directories, g.relations, "directory"); err != nil {
		return nil, err
	}
	return s, nil
}

// GoGraph properties support scalar lists, not nested maps. Full evidence is
// available on RETURN r and as JSON; bases is a queryable scalar projection.
func evidenceBases(r Relation) []string {
	var bases []string
	for _, e := range r.Evidence {
		if len(bases) == 0 || bases[len(bases)-1] != e.Basis {
			bases = append(bases, e.Basis)
		}
	}
	return bases
}

func evidenceJSON(r Relation) string { b, _ := json.Marshal(r.Evidence); return string(b) }

// newGraph takes ownership of the completed values; callers must not mutate them.
func newGraph(ctx context.Context, snapshot string, opts Options, out emission.Output, report analysis.GraphReport) (*Graph, error) {
	g := &Graph{
		snapshot: snapshot, nodes: out.Nodes, relations: out.Relations, parents: out.Parents, report: report,
		limits:  graphstore.Limits{Rows: opts.MaxResultRows, Bytes: opts.MaxResultBytes, Hops: opts.MaxQueryHops},
		timeout: opts.QueryTimeout,
	}
	if err := g.buildLevels(ctx); err != nil {
		return nil, err
	}
	return g, nil
}
