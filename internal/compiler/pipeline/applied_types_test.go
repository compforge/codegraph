package pipeline

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Interface and class heritage supply the same argument to inference through their bound extends edges.
// +link=component://docs/frontend/README.md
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
		bases := map[string]string{}
		for i, d := range f.Declarations {
			for _, e := range c.Resolution.Hierarchy.Clauses(ir.DeclarationRef(f.Path, i)) {
				if !e.Target.IsDeclaration() || e.Target.Path != f.Path {
					t.Fatal(e)
				}
				bases[d.Name] = f.Declarations[e.Target.Declaration].Name
			}
		}
		if len(bases) != 2 || bases["Page"] != "Box" || bases["Catalog"] != "Store" {
			t.Fatalf("base declarations: %v", bases)
		}
		for _, expr := range []string{"p.rows[0].title", "c.item.title"} {
			start := strings.Index(model, expr) + len(expr) - len("title")
			checkSourceMember(t, c, "model.ts", start, "model.ts", "Row", "title")
		}
		return
	}
	t.Fatal("missing inference pass")
}
