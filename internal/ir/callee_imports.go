package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// MissingCalleeImports follows the selected declaration's unresolved calls
// to the first missing static module on each proven import path.
// +spec=Only a unique route to an import statement can guide discovery.
// A missing export name alone cannot select a document.
// +link=component://docs/scheduler.md#按声明查找直接调用
func (r *Result) MissingCalleeImports(caller Ref) iter.Seq2[string, int] {
	return func(yield func(string, int) bool) {
		trace := calleeTrace{index: r.Index}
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
			var site SourceLocation
			var ok bool
			switch {
			case u.Direct != nil:
				site, ok = trace.missingModule(*u.Direct, "")
			case u.Qualifier != nil:
				name := r.Index.Files[caller.Path].Calls[u.Ordinal].Name
				site, ok = trace.missingModule(*u.Qualifier, name)
			}
			if ok && !yield(site.Path, site.Start) {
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
	index *Index
	edges map[moduleLink]int
}

// Index only on the first resolved hop and borrow edge ordinals for this
// query. A conflicting target makes the lookup ambiguous in either order.
func (t *calleeTrace) indexLinks() {
	t.edges = make(map[moduleLink]int)
	for i := range t.index.Edges {
		e := &t.index.Edges[i]
		key := moduleLink{source: e.Source}
		switch e.RelationKind {
		case pkg.Aliases:
			if t.index.Nodes[e.Source].Binding == nil {
				continue
			}
		case pkg.Exports:
			b := t.index.Nodes[e.Target].Binding
			if b == nil || b.ExportedName == "" {
				continue
			}
			key.member = b.ExportedName
		default:
			continue
		}
		if prev, ok := t.edges[key]; ok {
			if prev < 0 || t.index.Edges[prev].Target != e.Target {
				t.edges[key] = -1
				continue
			}
			if t.index.Edges[prev].Confidence.AtLeast(e.Confidence) {
				continue
			}
		}
		t.edges[key] = i
	}
}

func (t *calleeTrace) target(source Ref, member string) Ref {
	id, ok := t.edges[moduleLink{source: source, member: member}]
	if !ok || id < 0 {
		return Ref{}
	}
	e := &t.index.Edges[id]
	if !e.Confidence.AtLeast(Constrained) || e.Level == graph.O0 {
		return Ref{}
	}
	return e.Target
}

func (t *calleeTrace) missingModule(item Ref, member string) (SourceLocation, bool) {
	seen := make(map[Ref]bool)
	for item != (Ref{}) && !seen[item] {
		n := t.index.Nodes[item]
		b := n.Binding
		if b == nil || b.TypeOnly || b.Form == FormWildcard || n.Location == nil {
			break
		}
		// A local export can alias an import without a module of its own.
		if b.Site.Import >= 0 && b.ModuleStatus() != ModuleResolved {
			if b.module != nil && b.module.gap() == MissingModule {
				return SourceLocation{Path: n.Location.Path, Span: b.module.Span}, true
			}
			break
		}
		if t.edges == nil {
			t.indexLinks()
		}
		seen[item] = true
		item = t.target(item, "")
		if member != "" {
			item = t.target(item, member)
			member = ""
		}
	}
	return SourceLocation{}, false
}
