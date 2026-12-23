package golang

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=One AST supplies import identity, grouped declarations, type arguments
// and nested calls. Source locations stay byte-based across Unicode and directives.
func TestGoParserFacts(t *testing.T) {
	const src = `package client
import pkg "example.org/lib"
// 名称
//line mapped.go:200
type Box struct {
 // +spec=The payload is embedded.
 *pkg.Pair[int, pkg.Key]
 Left, Right string ` + "`json:\"field\"`" + `
}
func Use() { outer(inner[int](1)) }
`
	f, err := Extract(t.Context(), ir.Facts{Path: "client.go", Language: "go", Source: []byte(src)}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	text := func(s Span) string { return src[s.Start:s.End] }
	if text(f.PackageSpan) != "package client" || len(f.Imports) != 1 || f.Imports[0].Alias != "pkg" || f.Imports[0].Binding != "lib" || text(f.Imports[0].Span) != `pkg "example.org/lib"` {
		t.Fatal(f.Imports)
	}
	if len(f.Declarations) != 5 {
		t.Fatal(f.Declarations)
	}
	embedded, right := f.Declarations[1], f.Declarations[3]
	if text(embedded.Span) != "*pkg.Pair[int, pkg.Key]" || text(embedded.NameSpan) != "Pair" || embedded.QualifiedName != "Box.Pair" || len(embedded.Comments) != 1 {
		t.Fatal(embedded)
	}
	if text(right.Span) != "Right string `json:\"field\"`" || text(right.SignatureSpan) != "Left, Right string `json:\"field\"`" {
		t.Fatal(right)
	}
	if len(f.Calls) != 2 || text(f.Calls[0].Span) != "outer(inner[int](1))" || text(f.Calls[1].Span) != "inner[int](1)" || len(f.Calls[1].TypeArguments) != 1 || text(f.Calls[1].TypeArguments[0]) != "int" {
		t.Fatal(f.Calls)
	}
}

func TestGoParserRejectsPartialFacts(t *testing.T) {
	f := ir.Facts{Path: "incomplete.go", Language: "go", Source: []byte("package p; func Ok() {}; func bad(")}
	partial, err := Extract(t.Context(), f, time.Second)
	if err == nil || len(partial.Declarations) != 0 {
		t.Fatal(partial, err)
	}
	if _, err := Extract(t.Context(), f, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestComputedCalleeIdentity(t *testing.T) {
	const src = "package p; func run(ptr *func(), handlers []func(), i int) { (*ptr)(); handlers[i]() }"
	f, err := Extract(t.Context(), ir.Facts{Path: "run.go", Language: "go", Source: []byte(src)}, time.Second)
	if err != nil || len(f.Calls) != 2 {
		t.Fatal(f.Calls, err)
	}
	for i, want := range []struct{ name, operand string }{{"ptr", "(*ptr)"}, {"handlers", "handlers[i]"}} {
		c := f.Calls[i]
		at := c.CalleeSpan()
		if !c.Blocked || c.Name != want.name || src[at.Start:at.End] != want.operand || c.NameSpan.End != 0 {
			t.Fatalf("computed call %d: %+v", i, c)
		}
	}
}

// +case=Repeated calls through a copied method use the receiver facts of
// the source selector, just like a direct call.
func TestGoSharedReceiverHints(t *testing.T) {
	const src = "package p; func use(c Client){c.Load(); f:=c.Load; g:=f; f(); g()}"
	f, err := Extract(t.Context(), ir.Facts{Path: "use.go", Language: "go", Source: []byte(src)}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	receivers := map[Span]*GoType{}
	for _, ref := range f.References {
		if ref.Member && ref.Name == "Load" {
			receivers[ref.Span] = usage(ref.Extension).Receivers[0]
		}
	}
	if len(receivers) != 2 || len(f.Calls) != 3 {
		t.Fatal(f.Calls, receivers)
	}
	for _, call := range f.Calls {
		methods := usage(call.Extension).Methods
		if len(methods) != 1 || len(methods[0].receivers) != 1 || methods[0].receivers[0] != receivers[methods[0].at] {
			t.Fatalf("call %s did not reuse source: %+v", call.Name, methods)
		}
	}
}

// +case=A test view shares the production syntax, never its checked
// package. Repeated queries reuse the same package even after an error.
func TestGoSDKViewCache(t *testing.T) {
	ctx := t.Context()
	files := map[string]Facts{}
	for path, src := range map[string]string{"a.go": "package p;var X Missing", "a_test.go": "package p;type Missing int"} {
		f, err := Extract(ctx, Facts{Path: path, Language: "go", Source: []byte(src)}, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = f
	}
	scope := ir.NewBuildScope(files, "")
	org, err := (Adapter{}).Organize(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	c := newChecker()
	c.ctx, c.index = ctx, ir.NewIndex(files)
	c.index.RegisterEntities(org)
	for _, e := range org.Edges {
		c.index.Add(e)
	}
	view := packageView{root: org.Roots["a.go"]}
	prod := c.check(view)
	if prod == nil || c.check(view) != prod || prod.Scope().Lookup("Missing") != nil {
		t.Fatal("missing or contaminated production package")
	}
	view.tests = true
	tests := c.check(view)
	if tests == nil || c.check(view) != tests || tests == prod || tests.Scope().Lookup("Missing") == nil || len(c.files) != 2 {
		t.Fatal("test view did not reuse production syntax")
	}
}
