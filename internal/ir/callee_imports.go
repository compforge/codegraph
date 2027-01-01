package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// CalleeQuery borrows the module links prepared for this solve. The caller
// evaluates it against the same graph's completed uses before publication.
// +link=component://docs/resource.md#图视图与邻接索引
type CalleeQuery struct {
	caller Ref
	out    traversal
}

// +spec=Module preparation precedes call resolution. Borrow only existing
// outgoing rows so FinishResolution can still drop the rest of the index.
func (g *Graph) CalleeQuery(caller Ref) CalleeQuery {
	return CalleeQuery{caller: caller, out: g.Topology().preparedForward()}
}

// MissingImports follows the selected declaration's unresolved calls
// to the first missing static module on each proven import path.
// +spec=Only a unique route to a module import can guide discovery.
// A missing export name alone cannot select a document.
// +link=component://docs/scheduler.md#按声明查找直接调用
func (q CalleeQuery) MissingImports(r *Result) iter.Seq[ImportID] {
	return func(yield func(ImportID) bool) {
		caller := q.caller
		trace := calleeTrace{result: r, out: q.out}
		uses := r.Uses[caller.Path]
		for i := range uses {
			u := &uses[i]
			if u.Owner != caller.Declaration || u.Form != pkg.Calls {
				continue
			}
			// A call target is required at O1 for both supported call query levels.
			if u.gap(graph.GapContext{Through: graph.O1}).Kind != MissingTarget {
				continue
			}
			var site ImportID
			var ok bool
			switch {
			case u.Direct != nil:
				site, ok = trace.missingModule(*u.Direct, "")
			case u.Qualifier != nil:
				name := r.Files[caller.Path].Calls[u.Ordinal].Name
				site, ok = trace.missingModule(*u.Qualifier, name)
			}
			if ok && !yield(site) {
				return
			}
		}
	}
}

// An alias selects the next source item. A namespace needs one extra
// lookup by the member's exported name before following further aliases.
type moduleLink struct {
	source Ref
	member string
}

type calleeTrace struct {
	result *Result
	out    traversal
	links  map[moduleLink]*Edge
}

func (r *Result) linkMember(e *Edge) (string, bool) {
	switch e.RelationKind {
	case pkg.Aliases:
		return "", r.Nodes[e.Source].Binding != nil
	case pkg.Exports:
		if b := r.Nodes[e.Target].Binding; b != nil && b.ExportedName != "" {
			return b.ExportedName, true
		}
	}
	return "", false
}

// A conflict stays ambiguous even when a later edge has stronger evidence.
func mergeLink(prev, next *Edge) *Edge {
	if prev == nil || prev.Target != next.Target {
		return nil
	}
	if prev.Confidence.AtLeast(next.Confidence) {
		return prev
	}
	return next
}

// Without prepared rows, scan once on the first resolved hop. Share only
// module links across the caller's unresolved uses.
func (t *calleeTrace) indexLinks() {
	t.links = make(map[moduleLink]*Edge)
	for i := range t.result.Edges {
		e := &t.result.Edges[i]
		member, ok := t.result.linkMember(e)
		if !ok {
			continue
		}
		key := moduleLink{source: e.Source, member: member}
		if prev, found := t.links[key]; found {
			e = mergeLink(prev, e)
		}
		t.links[key] = e
	}
}

func (t *calleeTrace) lookup(key moduleLink) *Edge {
	if t.out.rows == nil {
		if t.links == nil {
			t.indexLinks()
		}
		return t.links[key]
	}

	node, ok := t.out.node(key.source)
	if !ok {
		return nil
	}
	var match *Edge
	for id := range t.out.edges(node) {
		e := &t.result.Edges[id]
		if member, ok := t.result.linkMember(e); !ok || member != key.member {
			continue
		}
		if match != nil {
			e = mergeLink(match, e)
			if e == nil {
				return nil
			}
		}
		match = e
	}
	return match
}

func (t *calleeTrace) target(source Ref, member string) Ref {
	e := t.lookup(moduleLink{source: source, member: member})
	if e == nil || !e.Confidence.AtLeast(Constrained) || e.Level == graph.O0 {
		return Ref{}
	}
	return e.Target
}

func (t *calleeTrace) missingModule(item Ref, member string) (ImportID, bool) {
	seen := make(map[Ref]bool)
	for item != (Ref{}) && !seen[item] {
		n := t.result.Nodes[item]
		b := n.Binding
		if b == nil || b.TypeOnly || b.Form == FormWildcard || n.Location == nil {
			break
		}
		// A local export can alias an import without a module of its own.
		if b.Site.Import >= 0 && b.ModuleStatus() != ModuleResolved {
			if b.module.gap() == MissingModule {
				return ImportID{Path: n.Location.Path, Ordinal: b.Site.Import}, true
			}
			break
		}
		seen[item] = true
		item = t.target(item, "")
		if member != "" {
			item = t.target(item, member)
			member = ""
		}
	}
	return ImportID{}, false
}
