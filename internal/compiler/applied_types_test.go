package compiler

import (
	"testing"

	"github.com/compforge/codegraph/internal/semantic"
)

// +case=Interface and class heritage supply the same argument to inference through their bound extends edges.
// +link=component://docs/languages.md
func TestAppliedTypes(t *testing.T) {
	const model = `interface Row { title: string }
interface Box<T> { rows: T[] }
interface Page extends Box<Row> {}
class Store<T> { item: T }
class Catalog extends Store<Row> {}
function run(p:Page, c:Catalog){return [p.rows[0].title, c.item.title]}`
	c := startProgram(t, map[string]string{"model.ts": model})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "inference" {
			continue
		}
		f := c.Scope.Files["model.ts"]
		bases, reads := 0, 0
		for i := range f.Declarations {
			for _, e := range c.Hierarchy.Clauses(semantic.DeclarationRef(f.Path, i)) {
				args := f.Values.TypeArguments[e.Span]
				if len(args) != 1 || args[0].Name != "Row" {
					t.Fatalf("base %q has arguments %+v", model[e.Span.Start:e.Span.End], args)
				}
				bases++
			}
		}
		for l, s := range c.Selections {
			if model[l.Span.Start:l.Span.End] != "title" {
				continue
			}
			if len(s.Members) != 1 || s.Receiver.Symbol.Anchor != semantic.DeclarationRef(f.Path, 0) || len(s.Receiver.Layers) != 0 || s.Receiver.Confidence != semantic.Constrained {
				t.Fatalf("title selection: %+v", s)
			}
			reads++
		}
		if bases != 2 || reads != 2 {
			t.Fatalf("got %d applications and %d title reads", bases, reads)
		}
		return
	}
	t.Fatal("missing inference pass")
}
