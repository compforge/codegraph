package graph

import (
	"cmp"
	"iter"
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/pkg"
)

// View borrows an immutable publication. Iteration orders keys, then detaches
// one selected value at a time. It never initializes the Cypher index.
// +link=component://docs/backend/graph.md#按范围读取
type View struct {
	graph   Facts
	level   string
	include func(string) bool
}

// View exposes published facts including cross-level and physical relations.
// Derived depends_on edges belong to Documents and Directories.
func (g Facts) View() View        { return View{graph: g} }
func (g Facts) Symbols() View     { return View{graph: g, level: "symbol"} }
func (g Facts) Documents() View   { return View{graph: g, level: "document"} }
func (g Facts) Directories() View { return View{graph: g, level: "directory"} }

// Within restricts a view by snapshot-relative path. The predicate must be
// stable during iteration. Nodes without a unique path are outside a scope.
// A relation is visible only when both endpoints are visible.
func (v View) Within(include func(string) bool) View {
	if include == nil {
		return v
	}
	if prior := v.include; prior != nil {
		v.include = func(path string) bool { return prior(path) && include(path) }
	} else {
		v.include = include
	}
	return v
}

func (v View) accepts(id string) bool {
	if v.include == nil {
		return true
	}
	n := v.graph.nodes[id]
	path := n.Path
	if path == "" && n.Location != nil {
		path = n.Location.Path
	}
	return path != "" && v.include(path)
}

func (v View) ids() iter.Seq[string] {
	g := v.graph
	switch v.level {
	case "symbol":
		return maps.Keys(g.levels.symbols)
	case "document":
		return maps.Keys(g.levels.documents.nodes)
	case "directory":
		return maps.Keys(g.levels.directories.nodes)
	default:
		return maps.Keys(g.nodes)
	}
}

// Nodes includes isolates. Values are caller-owned and ordered by ID.
func (v View) Nodes() iter.Seq[pkg.Node] {
	return func(yield func(pkg.Node) bool) {
		var ids []string
		for id := range v.ids() {
			if v.accepts(id) {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		for _, id := range ids {
			if !yield(cloneNode(v.graph.nodes[id])) {
				return
			}
		}
	}
}

// Relations returns dependencies first, then direct edges, each group in ID
// order. An optional list matches exact kinds. Proofs are detached on yield.
func (v View) Relations(kinds ...pkg.RelationKind) iter.Seq[pkg.Relation] {
	return func(yield func(pkg.Relation) bool) {
		wants := func(k pkg.RelationKind) bool { return len(kinds) == 0 || slices.Contains(kinds, k) }
		if wants(pkg.DependsOn) {
			for edge := range v.dependencies() {
				if !yield(edge) {
					return
				}
			}
		}
		g := v.graph
		// Physical edges have no entry in the edge table. Retain only the
		// child key needed to recover the parent and synthesize the evidence.
		type key struct{ id, child string }
		var keys []key
		if v.level == "" && v.include == nil && len(kinds) == 0 {
			keys = make([]key, 0, len(g.relations)+len(g.parents))
		}
		if wants(pkg.LocatedIn) && (v.level == "" || v.level == "directory") {
			for child, parent := range g.parents {
				if v.level == "directory" && (g.levels.directories.nodes[child] == "" || g.levels.directories.nodes[parent] == "") {
					continue
				}
				if v.accepts(child) && v.accepts(parent) {
					keys = append(keys, key{id: identity.ContainmentKey{Child: child, Parent: parent}.ID(), child: child})
				}
			}
		}
		if v.level != "directory" && (v.level != "document" || wants(pkg.LinksTo)) {
			// Resolve the scope once per node, even for high-degree symbols.
			var selected map[string]bool
			if v.include != nil {
				selected = map[string]bool{}
				for id := range v.ids() {
					if v.accepts(id) {
						selected[id] = true
					}
				}
				if len(selected) == 0 {
					return
				}
			}
			for id, e := range g.relations {
				if !wants(e.Kind) || selected != nil && (!selected[e.Source] || !selected[e.Target]) {
					continue
				}
				if v.level == "document" && e.Kind != pkg.LinksTo {
					continue
				}
				if v.level != "" && g.levels.relationLevel(e.Relation(id)) != v.level {
					continue
				}
				keys = append(keys, key{id: id})
			}
		}
		slices.SortFunc(keys, func(a, b key) int { return cmp.Compare(a.id, b.id) })
		for _, k := range keys {
			var r pkg.Relation
			if k.child != "" {
				r = g.containment(k.id, k.child, g.parents[k.child])
			} else {
				r, _ = g.SourceRelation(k.id)
			}
			if !yield(r) {
				return
			}
		}
	}
}

// SourceRelation looks up one source fact cited by a dependency's
// SourceRelationIDs. A derived edge or physical membership is not a proof.
func (g Facts) SourceRelation(id string) (pkg.Relation, bool) {
	edge, ok := g.relations[id]
	if !ok {
		return pkg.Relation{}, false
	}
	return cloneRelation(edge.Relation(id)), true
}

// Size counts raw nodes and relations, including physical membership.
func (g Facts) Size() (nodes, relations int) { return len(g.nodes), len(g.relations) + len(g.parents) }
