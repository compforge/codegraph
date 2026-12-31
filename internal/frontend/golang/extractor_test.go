package golang

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/compiler/analysis/dependency"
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
	if cap(f.Calls) != len(f.Calls) || cap(f.References) != len(f.References) {
		t.Fatal("extraction retained unused call or reference slots")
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
	c, view := testChecker(t, map[string]string{"a.go": "package p;var X Missing", "a_test.go": "package p;type Missing int"})
	loader := c.loader()
	prod := loader.check(view)
	if prod == nil || loader.check(view) != prod || prod.Scope().Lookup("Missing") != nil {
		t.Fatal("missing or contaminated production package")
	}
	view.tests = true
	tests := loader.check(view)
	if tests == nil || loader.check(view) != tests || tests == prod || tests.Scope().Lookup("Missing") == nil || len(loader.files) != 2 {
		t.Fatal("test view did not reuse production syntax")
	}
}

func testChecker(t *testing.T, sources map[string]string) (*checker, packageView) {
	t.Helper()
	ctx := t.Context()
	files := map[string]Facts{}
	for path, src := range sources {
		f, err := Extract(ctx, Facts{Path: path, Language: "go", Source: []byte(src)}, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = f
	}
	scope := ir.NewAnalysisScope(files)
	org, err := (Adapter{}).Organize(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	c := &checker{}
	index := ir.NewSources(ir.NewAnalysisScope(files)).Index
	index.RegisterNodes(org)
	for _, e := range org.Edges {
		index.Add(e)
	}
	if err := c.init(ctx, index); err != nil {
		t.Fatal(err)
	}
	return c, packageView{root: org.Roots["a.go"]}
}

// +case=An omitted embedding can supply a missing method, but ambiguity
// and an inaccessible pointer method remain checked negatives.
func TestGoSDKSelectionGaps(t *testing.T) {
	const source = `package p
	type Open struct{Missing}
	type Closed struct{Other Missing}
	type A struct{};func(A)Run(){}
	type B struct{};func(B)Run(){}
	type Ambiguous struct{A;B;Missing}
	func (*Open)Start(){}
	func Use(x Open,y Closed,z Ambiguous){x.Save(); y.Save(); z.Run(); Open{}.Start()}`
	c, view := testChecker(t, map[string]string{"a.go": source})
	c.loader().check(view)
	want := map[string]selectionGap{"x.Save": partialSelection, "y.Save": illegalSelection, "z.Run": illegalSelection, "}.Start": illegalSelection}
	for site, gap := range c.selectionGaps {
		key := source[site.Start-2 : site.End]
		if want[key] != gap {
			t.Fatal(key, gap)
		}
		delete(want, key)
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
}

// +case=Constructing the Go pipeline before admission allocates no SDK state.
// +link=component://docs/resource.md#计算与释放契约
func TestCheckerStartsAtReceiverBinding(t *testing.T) {
	unit := Pipeline()
	c := unit.State.(*checker)
	if c.fset != nil || c.packages != nil {
		t.Fatal("initialized SDK during pipeline construction")
	}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a.go": {Path: "a.go", Language: "go"}}), ir.Limits{})
	if err := c.bindReceivers(t.Context(), g, g.Scope.Names, 10); err != nil {
		t.Fatal(err)
	}
	if c.fset == nil || c.packages == nil || c.index == nil || c.index.Index != g.Index || c.index.contributions == nil {
		t.Fatal("missing checker at receiver binding")
	}
	index := c.index
	unit.State.Release()
	if index.contributions != nil || index.imports != nil {
		t.Fatal("retained package lookup on early exit")
	}
	if c.fset != nil || c.packages != nil || c.index != nil {
		t.Fatal("unit retained checker after early exit")
	}
}

// +case=Inference leaves a resolved method in the graph. Only the SDK
// evidence needed for later passes survives until call preparation.
// +link=component://docs/frontend/go.md#检查器的生命周期
func TestCheckerLifetime(t *testing.T) {
	const source = `package p
	type Task struct{ ID int }
	func (Task) Run() {}
	func id[T any](x T) T { return x }
	func Use() { t := id(Task{ID: 1}); t.Run() }`
	c, view := testChecker(t, map[string]string{"a.go": source})
	if c.loader().check(view) == nil || len(c.uses) == 0 || len(c.instances) == 0 || len(c.keys) == 0 {
		t.Fatal("missing package, name or generic instance evidence")
	}
	ctx := t.Context()
	g := ir.NewGraph(ir.NewAnalysisScope(c.index.Files), ir.Limits{TypeSteps: 100})
	g.Index = c.index.Index
	if err := g.Index.DeclareSources(ctx, g.Scope.Names); err != nil {
		t.Fatal(err)
	}
	if err := c.names(ctx, g, g.Scope.Names, 100); err != nil {
		t.Fatal(err)
	}
	if c.keys != nil {
		t.Fatal("retained composite keys after name binding")
	}
	if err := c.expressions(ctx, g, g.Scope.Names, 100); err != nil {
		t.Fatal(err)
	}
	if c.uses != nil || c.instances != nil || c.packages != nil || c.merged != nil || c.params != nil || c.results != nil {
		t.Fatal("retained inference state")
	}
	if err := c.members(ctx, g, g.Scope.Names, 100); err != nil {
		t.Fatal(err)
	}
	if c.selectionGaps != nil || len(c.selected) != 1 || len(c.applications) != 2 {
		t.Fatal("unexpected SDK state before call preparation")
	}
	for site := range c.selected {
		if len(g.Selections[site].Members) != 1 {
			t.Fatal("missing Run method in graph")
		}
	}
	if err := c.references(ctx, g, g.Scope.Names, 100); err != nil {
		t.Fatal(err)
	}
	if err := dependency.Classify(ctx, g); err != nil {
		t.Fatal(err)
	}
	if err := c.prepareCalls(ctx, g, g.Scope.Names, 100); err != nil {
		t.Fatal(err)
	}
	apps := g.Resolution.Inputs.Checked.Applications
	if len(apps) != 2 {
		t.Fatalf("got %d checked calls, want id and Run", len(apps))
	}
	for site, app := range apps {
		if app.UnknownType || app.Rejected {
			t.Fatalf("lost checked call at %v", site)
		}
	}
	if c.fset != nil || c.selected != nil || c.applications != nil || c.index != nil {
		t.Fatal("Go pass retained SDK state after preparing call inputs")
	}
}
