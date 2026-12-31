// Package inspect answers source-position queries on completed semantic facts.
package inspect

import (
	"cmp"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// Match keeps the semantic owner, before any publication policy folds a
// local initializer. Direct identifies an import independently of Bindings.
type Match struct {
	ir.Use
	Owner          ir.Ref
	Name, Receiver string
	Span           ir.Span
	Finding        *ir.Finding
}

// At returns all recorded uses containing a zero-based byte offset.
// +spec=Nested calls and callee reads overlap. Prefer narrower spans and
// preserve discovery order for ties, including distinct uses of one span.
// +link=component://docs/backend/README.md#按源码位置查询
func At(view ir.View, path string, offset int) []Match {
	var matches []Match
	for id, span := range view.UseSpans(path) {
		if offset < span.Start || offset >= span.End {
			continue
		}
		u, finding := view.Use(path, id)
		name, receiver, _ := view.Syntax(path, u.UseSite)
		matches = append(matches, Match{
			Use: u, Owner: ir.SourceRef(path, u.Owner), Name: name, Receiver: receiver, Span: span, Finding: finding,
		})
	}
	slices.SortStableFunc(matches, func(a, b Match) int {
		return cmp.Compare(a.Span.End-a.Span.Start, b.Span.End-b.Span.Start)
	})
	return matches
}
