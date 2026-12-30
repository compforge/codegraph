package semantics_test

import (
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Only compatible and partial applications can supply callback values.
// A rejected invocation still refers to its callee.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoOperandValidity(t *testing.T) {
	const prefix = "package p; type S struct{}; func Run(){}; func Partial(){}; func Bad(){};"
	const fn = "func Use(f func(),n uint8){ f() }"
	const method = "func(S) Use(f func(),n uint8){ f() }"
	for _, tc := range []struct{ name, decl, setup, call string }{
		{"direct", fn, "", "Use"},
		{"alias", fn, "use:=Use;", "use"},
		{"method", method, "", "S{}.Use"},
		{"method_value", method, "use:=S{}.Use;", "use"},
		{"literal", "", "use:=func(f func(),n uint8){ f() };", "use"},
	} {
		src := prefix + tc.decl + "\nfunc Entry(){" + tc.setup + tc.call + "(Run,0); " + tc.call + "(Partial,missing); " + tc.call + "(Bad,256) }"
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			t.Run(tc.name+"/"+string(level), func(t *testing.T) {
				g, _, err := cg.Analyze(t.Context(), "operands", []cg.Document{{Path: "app.go", Content: []byte(src)}}, cg.Options{Level: level})
				if err != nil {
					t.Fatal(err)
				}
				direct := 0
				want := map[string]bool{"Run": true, "Partial": true}
				for _, r := range g.Relations() {
					if r.Kind != cg.Calls {
						continue
					}
					n, _ := g.Node(r.Target)
					from, _ := g.Node(r.Source)
					if from.Name == "Entry" {
						direct++
					}
					if n.Name != "Run" && n.Name != "Partial" && n.Name != "Bad" {
						continue
					}
					if !want[n.Name] || len(r.Evidence) != 1 || r.Evidence[0].Basis != "callable_argument" {
						t.Errorf("unexpected callback %s at %+v", n.Name, r.Location)
					}
					delete(want, n.Name)
				}
				if direct != 3 {
					t.Errorf("got %d direct calls, want all three including the rejected call", direct)
				}
				if len(want) > 0 {
					t.Errorf("missing callbacks %v", want)
				}
			})
		}
	}
}
