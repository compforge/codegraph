package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
)

// The engine and the identities needed to decode its derived edges are published together.
type queryIndex struct {
	*graphstore.Store
	dependencies    map[string]pkg.Relation
	locationSources map[string]string // located_in ID to child
}

func (l *graphLevels) nodeKind(id string) (string, string) {
	if k, ok := l.symbols[id]; ok {
		return "symbol", string(k)
	}
	if k, ok := l.documents.nodes[id]; ok {
		return "document", string(k)
	}
	if k, ok := l.directories.nodes[id]; ok {
		return "directory", string(k)
	}
	return "", ""
}

func indexDependencies[N ~string](ctx context.Context, index *queryIndex, level dependencyLevel[N], facts emission.EdgeTable, name string) error {
	for r := range level.dependencies(facts) {
		if err := ctx.Err(); err != nil {
			return err
		}
		var kinds []string
		for _, id := range r.SourceRelationIDs {
			kind := string(facts[id].Kind)
			if !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
		}
		slices.Sort(kinds)
		props := map[string]any{
			"id": r.ID, "kind": string(r.Kind), "source": r.Source, "target": r.Target,
			"level": name, "confidence": string(r.Confidence), "sourceRelationIds": r.SourceRelationIDs, "sourceKinds": kinds,
		}
		if err := index.AddEdge(r.Source, r.Target, string(r.Kind), props); err != nil {
			return fmt.Errorf("index %s dependency %s -> %s: %w", name, r.Source, r.Target, err)
		}
		index.dependencies[r.ID] = r
	}
	return nil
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
		p := pkg.Path{}
		for _, n := range v.Nodes {
			x, err := g.project(n)
			if err != nil {
				return nil, err
			}
			p.Nodes = append(p.Nodes, x.(pkg.Node))
		}
		for _, r := range v.Relations {
			x, err := g.project(r)
			if err != nil {
				return nil, err
			}
			p.Relations = append(p.Relations, x.(pkg.Relation))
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
	s := &queryIndex{Store: graphstore.New(g.limits), dependencies: make(map[string]pkg.Relation), locationSources: make(map[string]string, len(g.parents))}
	for _, n := range g.nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		props := map[string]any{"id": n.ID, "kind": string(n.Kind), "name": n.Name, "qualifiedName": n.QualifiedName, "language": n.Language, "snapshot": g.report.Snapshot, "entrypoint": n.Entrypoint}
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
		if n.Kind == pkg.DocumentNodeKind || n.Kind == pkg.DirectoryNodeKind {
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
			for key, loc := range map[string]*pkg.Location{"manifestName": m.NameLocation, "manifestVersion": m.VersionLocation} {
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
		seen := map[pkg.MarkerKind]bool{}
		for _, kind := range []pkg.MarkerKind{pkg.Spec, pkg.Case, pkg.Rule, pkg.Link, pkg.Doc} {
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
	add := func(r pkg.Relation) error {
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
func evidenceBases(r pkg.Relation) []string {
	var bases []string
	for _, e := range r.Evidence {
		if len(bases) == 0 || bases[len(bases)-1] != e.Basis {
			bases = append(bases, e.Basis)
		}
	}
	return bases
}

func evidenceJSON(r pkg.Relation) string { b, _ := json.Marshal(r.Evidence); return string(b) }

// newGraph takes ownership of the completed values; callers must not mutate them.
