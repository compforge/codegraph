package golang

import (
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Import paths cannot prove implicit package names. A local with the
// same name as an explicit alias is not evidence for that import.
func TestGoPackageImports(t *testing.T) {
	const src = `package app
import (
    "example.org/a"
    "example.org/b"
    . "example.org/dot"
    _ "example.org/blank"
    alias "example.org/unused"
)
func Run() { alias := b.New(); alias.Save(); Start() }
func Other() { a.Save(); alias.Save() }
`
	f, err := Extract(t.Context(), ir.Facts{Path: "app.go", Language: "go", Source: []byte(src)}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	root := ir.DeclarationRef(f.Path, 0)
	got, err := PackageImports(t.Context(), []ir.Facts{f}, root)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, true, true, true, false} {
		if got[f.Path].Includes(i) != want {
			t.Errorf("import %s: demand=%+v", f.Imports[i].Path, got)
		}
	}
	f.Issues = []ir.Issue{{Code: "unsupported_resource"}}
	if got, err := PackageImports(t.Context(), []ir.Facts{f}, root); err != nil || got != nil {
		t.Fatalf("incomplete package: %v %v", got, err)
	}
}
