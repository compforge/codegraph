package pipeline

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/compiler/analysis/dependency"
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/frontend/golang"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

func callUses(g *ir.Graph, path string) []ir.Use {
	var calls []ir.Use
	for _, use := range g.Uses[path] {
		if use.Form == pkg.Calls {
			calls = append(calls, use)
		}
	}
	return calls
}

// +case=An interface argument adds a possible target only after calls bind. Finalization preserves both proofs.
// +link=component://docs/compiler/README.md
func TestSemanticGraphPasses(t *testing.T) {
	for _, level := range []analysis.Level{analysis.O2, analysis.O1} {
		t.Run(string(level), func(t *testing.T) {
			checkSemanticGraphPasses(t, Plan(level))
		})
	}
}

func checkSemanticGraphPasses(t *testing.T, plan ir.AnalysisPlan) {
	ctx := t.Context()
	files := map[string]ir.Facts{}
	for path, src := range map[string]string{
		"api.go":    "package p\ntype Sink interface { Send() }\nfunc Run(s Sink){s.Send()}",
		"client.go": "package p\ntype Client struct{}\nfunc (Client) Send(){}\ntype ID int\nfunc Input() int{return 1}\nfunc Start(){Run(Client{}); _=ID(Input())}",
	} {
		f, err := frontend.Extract(ctx, path, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = f
	}
	input, _ := frontend.Prepare(ir.NewSources(ir.NewAnalysisScope(files)), plan)
	c := Config{Limits: ir.Limits{Entities: 100, Relations: 200, Evidence: 300}}.start(input)
	var injection ir.SourceLocation
	var finalized bool
	for _, p := range c.passes() {
		if err := p.run(ctx); err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		if p.name != "finalize dependencies" {
			if c.Index.Occurrences != nil {
				t.Fatalf("%s published occurrences prematurely", p.name)
			}
			for _, e := range c.Index.Edges {
				if e.RelationKind == pkg.Calls {
					t.Fatalf("%s published a call prematurely", p.name)
				}
			}
		}
		switch p.name {
		case "references":
			var conversions int
			for _, b := range c.Bindings {
				if b.Operation == ir.TypeConversion {
					conversions++
				}
			}
			if conversions != 1 || len(c.Calls) != 0 {
				t.Fatalf("conversions=%d calls=%v", conversions, c.Calls)
			}
		case "classify applications":
			if len(c.Calls["client.go"]) != 2 || len(c.Calls["api.go"]) != 1 {
				t.Fatalf("sites: %v", c.Calls)
			}
		case "calls":
			if got := c.Calls["api.go"][0].Targets; len(got) != 1 || got[0].Target.Path != "api.go" {
				t.Fatalf("direct targets: %v", got)
			}
		case "arguments":
			at, app := checkedApplication(t, c, "client.go", 0)
			injection = at
			if len(app.Slots) != 1 || len(c.Calls["api.go"][0].Targets) != 1 {
				t.Fatal(app.Slots, c.Calls["api.go"])
			}
			a := app.Slots[0]
			if a.Slot != 0 || c.Index.Nodes[a.ParameterType].Name != "Sink" || c.Index.Nodes[a.ArgumentType].Name != "Client" {
				t.Fatal(a)
			}
		case "interface dispatch":
			got := c.Calls["api.go"][0].Targets
			if len(got) != 2 || got[1].Target.Path != "client.go" || got[1].Confidence != ir.Speculative || got[1].Location == nil || *got[1].Location != injection {
				t.Fatalf("dispatch: %v", got)
			}
		case "discover uses":
			if c.Calls != nil || c.Discovery != nil {
				t.Fatal("discovery retained consumed inputs")
			}
			var found bool
			for _, u := range c.Uses["api.go"] {
				if u.Form == pkg.Calls && len(u.Bindings) == 2 && u.Bindings[1].Roles == ir.RoleCall {
					found = true
				}
			}
			if !found {
				t.Fatal("use lost the interface or the implementation")
			}
		case "finalize dependencies":
			for _, u := range c.Index.Occurrences["api.go"] {
				if u.Kind != pkg.Calls {
					continue
				}
				if len(u.Edges) != 2 {
					t.Fatalf("wrong call occurrence: %v", u)
				}
				for _, id := range u.Edges {
					if c.Index.Edges[id].RelationKind != pkg.Calls {
						t.Fatal("use points at an unrelated edge")
					}
				}
				finalized = true
			}
		}
	}
	if !finalized {
		t.Fatal("missing call occurrence")
	}
}

// +case=An extra call proof is charged before it can change the graph.
func TestProofBudgetAcrossPasses(t *testing.T) {
	f := ir.Facts{Path: "a", References: []ir.Reference{{Kind: ir.CallTargetUse}}, Calls: []ir.Call{{CalleeReference: 1}}}
	graph := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": f}), ir.Limits{})
	target := ir.DocumentRef("b")
	if err := graph.Bind(f, 0, ir.ReferenceBinding{Targets: []ir.BindingTarget{{Ref: target}}}, 1); err != nil {
		t.Fatal(err)
	}
	if err := dependency.Classify(t.Context(), graph); err != nil {
		t.Fatal(err)
	}
	site := &graph.Calls["a"][0]
	if err := graph.BindCall(site, 1, ir.UseBinding{Target: target}); err != ir.ErrEvidenceLimit || len(site.Targets) != 0 {
		t.Fatal(site, err)
	}
}

// +case=A candidate call does not explain a missing name binding. Suppress only duplicate diagnostics.
func TestCallAndReferenceFindings(t *testing.T) {
	token := ir.Span{Start: 2, End: 5}
	f := ir.Facts{Path: "a", References: []ir.Reference{{Name: "run", Kind: ir.CallTargetUse, Span: token, Owner: -1}}, Calls: []ir.Call{{CalleeReference: 1, Name: "run", NameSpan: token, Span: ir.Span{Start: 0, End: 7}}}}
	for _, candidate := range []bool{true, false} {
		g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": f}), ir.Limits{})
		if err := g.Bind(f, 0, ir.ReferenceBinding{Reason: "member_not_bound"}, 2); err != nil {
			t.Fatal(err)
		}
		if err := dependency.Classify(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		site := &g.Calls["a"][0]
		want := "dynamic_call"
		if candidate {
			if err := g.BindCall(site, 2, ir.UseBinding{Target: ir.DocumentRef("b"), Evidence: ir.Evidence{Confidence: ir.Speculative}}); err != nil {
				t.Fatal(err)
			}
			want = "unresolved_reference"
		} else {
			g.RecordUnbound(site, ir.DynamicCallee)
		}
		if err := dependency.PrepareDiscovery(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		if err := dependency.DiscoverUses(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		findings := slices.Collect(g.Findings())
		if len(findings) != 1 || findings[0].Code != want {
			t.Fatalf("candidate=%v got %v", candidate, findings)
		}
	}
}

// +case=An unresolved composite key may still be a value expression. Only a proven field is a write.
func TestCompositeKeyNeedsBinding(t *testing.T) {
	f := ir.Facts{Path: "a.go", Language: "go", References: []ir.Reference{{Kind: ir.CompositeKeyUse, Name: "Key", Owner: -1}}}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f})
	for _, resolved := range []bool{false, true} {
		g := ir.NewGraph(scope, ir.Limits{})
		b := ir.ReferenceBinding{Operation: pkg.Writes, Basis: "composite_field"}
		want := pkg.Reads
		if resolved {
			b.Targets = []ir.BindingTarget{{Ref: ir.DeclarationRef("type.go", 0), Confidence: ir.Constrained}}
			want = pkg.Writes
		}
		if err := g.Bind(f, 0, b, 1); err != nil {
			t.Fatal(err)
		}
		if err := dependency.PrepareDiscovery(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		if err := dependency.DiscoverUses(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		if err := dependency.Finalize(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		if ops := g.Index.Occurrences[f.Path]; len(ops) != 1 || ops[0].Kind != want {
			t.Fatalf("resolved=%v occurrences=%v", resolved, ops)
		}
	}
}

// +case=The JS importer runs before the TS re-export, yet both see the complete module graph.
// +link=component://docs/compiler/README.md
func TestModuleTargetsAcrossLanguages(t *testing.T) {
	files := map[string]ir.Facts{}
	for path, src := range map[string]string{
		"app.js":    "import { run } from './bridge'; export function start(){ run() }",
		"bridge.ts": "export { run } from './impl'",
		"impl.tsx":  "export function run() {}",
	} {
		f, err := frontend.Extract(t.Context(), path, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = f
	}
	input, _ := frontend.Prepare(ir.NewSources(ir.NewAnalysisScope(files)), ir.AnalysisPlan{})
	c := Config{Limits: ir.Limits{Entities: 100, Relations: 200, Evidence: 300}}.start(input)
	for _, step := range c.passes() {
		// Each compiler prepares its own export rules. All module targets must
		// be ready when the shared linker starts.
		if step.name == "link exports" {
			for path, want := range map[string]string{"app.js": "bridge.ts", "bridge.ts": "impl.tsx"} {
				f := files[path]
				if len(f.Imports) != 1 {
					t.Fatalf("%s: %v", path, f.Imports)
				}
				node := c.Index.Nodes[ir.ImportItemRef(path, 0, 0)]
				if node.Binding == nil || node.Binding.ModuleStatus() != ir.ModuleResolved {
					t.Fatalf("%s: module status unavailable before linking exports", path)
				}
				match := c.Index.ModuleResolution(path, 0).Match()
				if !slices.Equal(match.Documents, []string{want}) {
					t.Fatalf("%s: %+v", path, match)
				}
			}
			if len(importTargets(c.Index, ir.DocumentRef("app.js"))) != 0 {
				t.Fatal("module resolution already published an import")
			}
		}
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "exports":
			if len(c.Preparation.ExportRules) == 0 || len(c.Index.Exports) != 0 {
				t.Fatalf("expected unlinked rules: %+v", c.Preparation.ExportRules)
			}
		case "link exports":
			b := c.Index.Exports[ir.ExportKey{Path: "bridge.ts", Name: "run"}]
			if len(b.Items) != 1 || b.Items[0].Ref != ir.ImportItemRef("bridge.ts", 0, 0) || len(b.Values) != 1 || b.Values[0].Path != "impl.tsx" || !slices.Equal(b.Declarations, b.Values) {
				t.Fatalf("navigation and terminal: %+v", b)
			}
			if c.Index.Nodes[ir.ImportItemRef("app.js", 0, 0)].BoundImport() != nil || len(importTargets(c.Index, ir.DocumentRef("app.js"))) != 0 {
				t.Fatal("linking already published an import")
			}
		case "imports":
			b := c.Index.Nodes[ir.ImportItemRef("app.js", 0, 0)].BoundImport().Targets
			if b == nil || b != &c.Index.Exports[ir.ExportKey{Path: "bridge.ts", Name: "run"}].BindingTargets {
				t.Fatal("exact import did not borrow export targets")
			}
			if len(b.Items) != 1 || b.Items[0].Ref != ir.ImportItemRef("bridge.ts", 0, 0) || len(b.Values) != 1 || b.Values[0].Path != "impl.tsx" || len(c.Resolution.Names) != 0 {
				t.Fatalf("expected bound item before name resolution: %+v", b)
			}
		}
	}
	sites := callUses(c.Graph, "app.js")
	if len(sites) != 1 || len(sites[0].Bindings) != 1 || sites[0].Bindings[0].Target.Path != "impl.tsx" {
		t.Fatalf("call did not follow re-export: %+v", sites)
	}
}

// +case=The two names share a module, but only the missing name owns a
// failure. Discovery can read it after the target sets have been released.
// +link=component://docs/ir/README.md#导入完整性
func TestImportBindingLifetime(t *testing.T) {
	c := startProgram(t, map[string]string{
		"api.ts": "export function run() {}",
		"app.ts": "import {run, missing} from './api'; run(); missing()",
	})
	if err := c.run(t.Context(), c.preparationPhases()); err != nil {
		t.Fatal(err)
	}
	run, missing := ir.ImportItemRef("app.ts", 0, 0), ir.ImportItemRef("app.ts", 0, 1)
	targets := c.Index.Nodes[run].BoundImport()
	if targets == nil || targets.Targets != &c.Index.Exports[ir.ExportKey{Path: "api.ts", Name: "run"}].BindingTargets {
		t.Fatal("import lost its export targets")
	}
	c.FinishPreparation()
	for _, ref := range []ir.Ref{run, missing} {
		if c.Index.Nodes[ref].BoundImport() != nil {
			t.Fatal("retained temporary binding", ref)
		}
	}
	if c.Index.Nodes[run].ImportFailure() != "" || c.Index.Nodes[missing].ImportFailure() != "export_not_bound" {
		t.Fatal("lost or shared a name failure")
	}
}

// +case=Each built-in declares the passes it participates in before any files are bound.
func TestLanguagePipelines(t *testing.T) {
	python := []string{"reaching definitions", "module targets", "exports", "imports", "heritage", "names", "guard operands", "flow conditions", "type narrowing", "inference", "references", "receiver operands", "calls"}
	typed := []string{"module targets", "exports", "imports", "heritage", "object operands", "names", "inference", "references", "reaching definitions", "receiver operands", "calls", "arguments", "dispatch"}
	for lang, want := range map[string][]string{
		"go":         {"imports", "receivers", "heritage", "contracts", "names", "signatures", "callables", "inference", "members", "references", "prepare Go calls", "calls", "arguments", "interface dispatch", "callback dispatch"},
		"python":     python,
		"javascript": typed,
		"typescript": typed,
		"tsx":        typed,
		"gomod":      nil,
	} {
		input, _ := frontend.Prepare(ir.NewSources(ir.NewAnalysisScope(map[string]ir.Facts{"input": {Path: "input", Language: lang}})), ir.AnalysisPlan{})
		c := Config{}.start(input)
		pipeline := c.units[0].Pipeline
		var got []string
		for _, passes := range [][]extension.Pass{pipeline.Prepare, pipeline.Link, pipeline.Bind, pipeline.PrepareCalls, callPasses(pipeline.Calls)} {
			for _, pass := range passes {
				got = append(got, pass.Name)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s passes %v, want %v", lang, got, want)
		}
	}
}

// +case=The value of a lexical alias is known before references and calls bind.
// +link=component://docs/compiler/README.md
func TestReceiverValueFeedsBindingAndCalls(t *testing.T) {
	const src = "import { Client } from './client'; export function run(client: Client) { const alias = client; alias.send() }"
	c := startProgram(t, map[string]string{"app.ts": src, "client.ts": "export class Client { send() {} }"})
	files := c.Scope.Files
	key := func(at int, name string) ir.ExpressionKey {
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: at, End: at + len(name)}}
	}
	use := key(strings.LastIndex(src, "alias"), "alias")
	decl := key(strings.Index(src, "alias"), "alias")
	decl.Role = ir.DeclarationType
	steps := 0
	var target ir.Ref
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if steps != 0 && c.Values.Steps != steps {
			t.Fatalf("%s restarted inference", step.name)
		}
		switch step.name {
		case "inference":
			steps = c.Values.Steps
			v, ok := c.Values.Lookup(use)
			if !ok || steps == 0 || !slices.Equal(v.Inputs, []ir.ExpressionKey{decl}) || len(v.Types) != 1 {
				t.Fatalf("receiver before binding: %+v steps=%d bindings=%d", v, steps, len(c.Bindings))
			}
			if typ := v.Types[0].Symbol.Anchor; typ.Path != "client.ts" || c.Index.Nodes[typ].Name != "Client" {
				t.Fatalf("type: %+v", typ)
			}
		case "references":
			for _, b := range c.Bindings {
				if b.Path == "app.ts" && files[b.Path].References[b.Reference].Name == "send" && len(b.Targets) == 1 {
					target = b.Targets[0].Ref
				}
			}
			if target.Path != "client.ts" || c.Index.Nodes[target].Name != "send" {
				t.Fatalf("bound method: %+v", target)
			}
		case "calls":
			calls := c.Calls["app.ts"]
			if len(calls) != 1 || len(calls[0].Targets) != 1 || calls[0].Targets[0].Target != target {
				t.Fatalf("call: %+v", calls)
			}
		}
	}
	if !slices.ContainsFunc(c.Index.Edges, func(e ir.Edge) bool {
		return e.RelationKind == pkg.Calls && e.Target == target && c.Index.Nodes[e.Source].Name == "run"
	}) {
		t.Fatal("missing call from run to Client.send")
	}
}

// +case=An imported static factory can return a type shadowed by a class in the caller.
// +link=component://docs/compiler/README.md
func TestFactorySelectionAndSignature(t *testing.T) {
	const src = "import { Factory } from './model'; class Session {} export async function run(){ const item = await Factory.open(); item.save() }"
	const model = "export class Session { save() {} } export class Factory { static async open(): Promise<Session> { throw 0 } }"
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	site := func(name string) ir.SourceLocation {
		start := strings.LastIndex(src, name)
		return ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(name)}}
	}
	var factory, open, session, save ir.Ref
	for i, d := range c.Scope.Files["model.ts"].Declarations {
		ref := ir.DeclarationRef("model.ts", i)
		switch d.Name {
		case "Factory":
			factory = ref
		case "Session":
			session = ref
		case "open":
			open = ref
		case "save":
			save = ref
		}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "names":
			b := c.Resolution.Names[site("Factory")]
			if len(b.Targets) != 1 || b.Targets[0].Ref != factory || len(c.Selections) != 0 || c.Index.Nodes[open].Signature() != nil {
				t.Fatalf("factory binding: %+v", b)
			}
		case "signatures":
			t.Fatal("unexpected eager signature pass")
		case "inference":
			for token, want := range map[string]ir.Ref{"open": open, "save": save} {
				sel := c.Selections[site(token)]
				if !sel.Known || len(sel.Members) != 1 || sel.Members[0].Ref != want {
					t.Fatalf("%s: %+v", token, sel)
				}
			}
			if c.Selections[site("save")].Receiver.Symbol.Anchor != session || len(c.Calls) != 0 {
				t.Fatal("receiver must be known before call resolution")
			}
		case "references":
			for token, want := range map[string]ir.Ref{"open": open, "save": save} {
				b := calleeForTest(t, c.Graph, "app.ts", token)
				if b == nil || len(b.Targets) != 1 || b.Targets[0].Ref != want {
					t.Fatalf("%s: %+v", token, b)
				}
			}
		case "calls":
			calls := c.Calls["app.ts"]
			if len(calls) != 2 {
				t.Fatalf("calls: %+v", calls)
			}
			for _, site := range calls {
				if site.Callee == nil || len(site.Callee.Targets) != 1 || len(site.Targets) != 1 || site.Targets[0].Target != site.Callee.Targets[0].Ref {
					t.Fatalf("call lost selection: %+v", site)
				}
			}
		}
	}
}

// +case=Go result projection follows the callee declaration and the selected result slot, even when the caller sorts first.
func TestGoSignatureResultSlot(t *testing.T) {
	const src = "package p; func run(){ _, item := Load(); item.Save() }"
	c := startProgram(t, map[string]string{"app.go": src, "lib.go": "package p; type Item struct{}; func (Item) Save(){}; func Load()(int, Item){return 1,Item{}}"})
	site := func(name string) ir.Span {
		start := strings.Index(src, name)
		return ir.Span{Start: start, End: start + len(name)}
	}
	var load ir.Ref
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "names":
			b := calleeForTest(t, c.Graph, "app.go", "Load")
			if b == nil || len(b.Targets) != 1 || b.Targets[0].Path != "lib.go" {
				t.Fatalf("function: %+v", b)
			}
			load = b.Targets[0].Ref
			binding := c.Resolution.Names[ir.SourceLocation{Path: "app.go", Span: site("Load")}]
			if len(binding.Targets) != 1 || binding.Targets[0].Ref != load {
				t.Fatalf("callable: %+v", binding)
			}
		case "signatures":
			sig := c.Index.Nodes[load].Signature()
			if sig == nil || len(sig.Results) != 2 || c.Index.Nodes[sig.Result(1).Symbol.Anchor].Name != "Item" {
				t.Fatalf("slots: %+v", sig)
			}
		case "members":
			s := c.Selections[ir.SourceLocation{Path: "app.go", Span: site("Save")}]
			if !s.Known || s.Receiver.Symbol != c.Index.Nodes[load].Signature().Result(1).Symbol || len(s.Members) != 1 || c.Index.Nodes[s.Members[0].Ref].Name != "Save" {
				t.Fatalf("selector: %+v", s)
			}
		}
	}
}

// +case=The SDK substitutes the receiver argument before the result
// flows through a callable whose own declaration is unavailable.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoSelectedResultIdentity(t *testing.T) {
	const src = "package p; func use(c Client[Item]){var load Factory = c.Open; _, v := load(); v.Save()}"
	c := startProgram(t, map[string]string{
		"use.go":    src,
		"client.go": "package p; type Client[T any] struct{}; func (Client[T]) Open()(int,*T){panic(0)}",
		"item.go":   "package p; type Item struct{}; func (*Item) Save(){}",
		"other.go":  "package p; type T struct{}; func (*T) Save(){}",
	})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "members" {
			continue
		}
		start := strings.Index(src, "Save")
		s := c.Selections[ir.SourceLocation{Path: "use.go", Span: ir.Span{Start: start, End: start + len("Save")}}]
		if !s.Known || len(s.Members) != 1 || s.Members[0].Path != "item.go" || s.Members[0].Confidence != ir.Constrained {
			t.Fatalf("instantiated result: %+v", s)
		}
		return
	}
	t.Fatal("missing members step")
}

// +case=Two applications of one function retain independent result
// identities through a local copy, even without the callable type file.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoInstanceResultIdentity(t *testing.T) {
	const src = `package p
func use(){
 var a First = Open[A]
 var b Second = Open[B]
 copyA := a
 copyA().Run()
 b().Run()
}`
	c := startProgram(t, map[string]string{
		"use.go":  src,
		"open.go": "package p; func Open[T any]() *T {panic(0)}",
		"a.go":    "package p; type A struct{}; func(*A) Run(){}",
		"b.go":    "package p; type B struct{}; func(*B) Run(){}",
	})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "members" {
			continue
		}
		for start, path := range map[int]string{strings.Index(src, "Run"): "a.go", strings.LastIndex(src, "Run"): "b.go"} {
			s := c.Selections[ir.SourceLocation{Path: "use.go", Span: ir.Span{Start: start, End: start + 3}}]
			if !s.Known || len(s.Members) != 1 || s.Members[0].Path != path || s.Members[0].Confidence != ir.Constrained {
				t.Fatalf("want %s, got %+v", path, s)
			}
		}
		return
	}
	t.Fatal("missing members step")
}

// +case=Instantiated method results keep the second argument in slot one.
// The unavailable first argument does not shift a later field binding.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoAppliedResultIdentity(t *testing.T) {
	const src = "package p; func use(c Client[Item]){var load Factory=c.Open; load().Value.Save()}"
	c := startProgram(t, map[string]string{
		"use.go":    src,
		"client.go": "package p; type Client[T any] struct{};func(Client[T]) Open() *Pair[any,*T]{panic(0)}",
		"pair.go":   "package p;type Pair[K,V any] struct{ Value V; Next *Pair[K,V] }",
		"item.go":   "package p;type Item struct{};func(*Item) Save(){}",
	})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "members" {
			continue
		}
		for name, file := range map[string]string{"Value": "pair.go", "Save": "item.go"} {
			start := strings.Index(src, name)
			s := c.Selections[ir.SourceLocation{Path: "use.go", Span: ir.Span{Start: start, End: start + len(name)}}]
			if !s.Known || len(s.Members) != 1 || s.Members[0].Path != file || s.Members[0].Confidence != ir.Constrained {
				t.Fatalf("%s: %+v", name, s)
			}
		}
		return
	}
	t.Fatal("missing members step")
}

// +case=An invalid alias body leaves the two applications of the same
// declaration independent, even when both calls go through local copies.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoInvalidInstanceBindings(t *testing.T) {
	const src = `package p
func use(){
 var fa Factory = Open[A]
 var fb Factory = Open[B]
 a,b:=fa,fb
 a().Item.Save()
 b().Item.Save()
}`
	c := startProgram(t, map[string]string{
		"use.go":     src,
		"factory.go": "package p; type Pair[K,V any] struct{ Item V }; type Row[T any] = Pair[Missing,*T]; func Open[T any]() Row[T]{panic(0)}",
		"a.go":       "package p;type A struct{};func(*A) Save(){}",
		"b.go":       "package p;type B struct{};func(*B) Save(){}",
	})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "members" {
			continue
		}
		for start, file := range map[int]string{strings.Index(src, "Save"): "a.go", strings.LastIndex(src, "Save"): "b.go"} {
			s := c.Selections[ir.SourceLocation{Path: "use.go", Span: ir.Span{Start: start, End: start + 4}}]
			if !s.Known || len(s.Members) != 1 || s.Members[0].Path != file || s.Members[0].Confidence != ir.Constrained {
				t.Fatalf("want %s, got %+v", file, s)
			}
		}
		return
	}
	t.Fatal("missing members step")
}

// +case=Both a defined receiver with fixed arguments and an interface
// method retain the second argument through an incomplete nested alias.
// +link=component://docs/frontend/go.md#不完整的泛型结果
func TestGoNestedResultSelection(t *testing.T) {
	const src = "package p; func use(c Local, l Loader[Other,Item]){var f Factory=c.Load; f()[0][1].Value.Save(); l.Open()[0][1].Value.Save()}"
	c := startProgram(t, map[string]string{
		"use.go":    src,
		"client.go": "package p; type Client[K,V any] struct{ Load func() []Row[V] }; type Local Client[Other,Item]; type Loader[K,V any] interface{Open() []Row[V]}",
		"row.go":    "package p; type Row[T any]=map[int]Pair[Missing,*T]; type Pair[K,V any] struct{ Value V }",
		"item.go":   "package p; type Item struct{}; func(*Item) Save(){}",
		"other.go":  "package p; type Other struct{}; func(*Other) Save(){}",
	})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "members" {
			continue
		}
		for name, path := range map[string]string{"Load": "client.go", "Open": "client.go", "Value": "row.go", "Save": "item.go"} {
			for _, start := range []int{strings.Index(src, "."+name) + 1, strings.LastIndex(src, "."+name) + 1} {
				s := c.Selections[ir.SourceLocation{Path: "use.go", Span: ir.Span{Start: start, End: start + len(name)}}]
				if !s.Known || len(s.Members) != 1 || s.Members[0].Path != path || s.Members[0].Confidence != ir.Constrained {
					t.Fatalf("want %s in %s, got %+v", name, path, s)
				}
			}
		}
		return
	}
	t.Fatal("missing members step")
}

// +case=Two paths to a generic interface name one method declaration.
// Its two instances may disagree only after projecting the shared field.
// +link=component://docs/frontend/go.md#不完整的泛型结果
func TestGoMergedResultSelection(t *testing.T) {
	const src = "package p;func use(c Both[A,B]){f:=c.Load;f().Value.Save()}"
	for _, embed := range []string{"Left[X];Right[Y]", "Right[Y];Left[X]", "Right[X];Left[X]"} {
		c := startProgram(t, map[string]string{
			"use.go":    src,
			"loader.go": "package p;type Loader[T any] interface{Load() Row[T]};type Left[T any] interface{Loader[T]};type Right[T any] interface{Loader[T]};type Both[X,Y any] interface{" + embed + "}",
			"row.go":    "package p;type Row[T any]=Pair[Missing,*T];type Pair[K,V any]struct{Value V}",
			"a.go":      "package p;type A struct{};func(*A)Save(){}",
			"b.go":      "package p;type B struct{};func(*B)Save(){}",
		})
		for _, step := range c.passes() {
			if err := step.run(t.Context()); err != nil {
				t.Fatal(err)
			}
			if step.name == "members" {
				break
			}
		}
		checkSourceMember(t, c, "use.go", strings.Index(src, "Load"), "loader.go", "Loader", "Load")
		checkSourceMember(t, c, "use.go", strings.Index(src, "Value"), "row.go", "Pair", "Value")
		start := strings.Index(src, "Save")
		s := c.Selections[ir.SourceLocation{Path: "use.go", Span: ir.Span{Start: start, End: start + 4}}]
		if strings.Contains(embed, "Right[X]") {
			if !s.Known || len(s.Members) != 1 || s.Members[0].Path != "a.go" {
				t.Fatalf("%s: missing shared receiver %+v", embed, s)
			}
		} else if !s.Known || len(s.Members) != 0 {
			t.Fatalf("%s: conflicting receiver selected %+v", embed, s)
		}
	}
}

// +case=The SDK selects the same field for two defined types, but
// their underlying applications bind different result arguments.
// +link=component://docs/frontend/go.md#不完整的泛型结果
func TestGoDefinedFieldResultIdentity(t *testing.T) {
	const src = `package p
func use(c Outer[A,B], d Defined[B,A]){
 var a Factory = c.Field
 var b Factory = d.Field
 a()[0].Save()
 b()[0].Save()
}`
	c := startProgram(t, map[string]string{
		"use.go":    src,
		"outer.go":  "package p; type Defined[X,Y any] Client[Y,X];type Outer[X,Y any] struct{*Defined[X,Y]}",
		"client.go": "package p; type Client[X,Y any] struct{ Field func() map[any]*Y }",
		"a.go":      "package p;type A struct{};func(*A) Save(){}",
		"b.go":      "package p;type B struct{};func(*B) Save(){}",
	})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "members" {
			continue
		}
		for start, file := range map[int]string{strings.Index(src, "Save"): "a.go", strings.LastIndex(src, "Save"): "b.go"} {
			s := c.Selections[ir.SourceLocation{Path: "use.go", Span: ir.Span{Start: start, End: start + 4}}]
			if !s.Known || len(s.Members) != 1 || s.Members[0].Path != file || s.Members[0].Confidence != ir.Constrained {
				t.Fatalf("want %s, got %+v", file, s)
			}
		}
		return
	}
	t.Fatal("missing members step")
}

// +case=A test-only method shadows a promoted method only at test sites.
// +link=component://docs/frontend/go.md#不完整的泛型结果
func TestGoSelectionViews(t *testing.T) {
	const prod = "package p; type Base struct{}; func(Base) Save(){}; type Item struct{Base}; func use(v Item){v.Save()}"
	const test = "package p; func(Item) Save(){}; func check(v Item){v.Save()}"
	sources := map[string]string{"item.go": prod, "item_test.go": test}
	c := startProgram(t, sources)
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name == "members" {
			for path, src := range sources {
				start := strings.LastIndex(src, "Save")
				s := c.Selections[ir.SourceLocation{Path: path, Span: ir.Span{Start: start, End: start + 4}}]
				if !s.Known || len(s.Members) != 1 || s.Members[0].Path != path || s.Members[0].Confidence != ir.Constrained {
					t.Fatalf("want Save from %s, got %+v", path, s)
				}
			}
			return
		}
	}
	t.Fatal("missing members step")
}

// +case=The expression type and the declaring type of a promoted
// member have separate identities, including through a pointer alias.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoCheckedReceiverIdentity(t *testing.T) {
	const src = "package p; func use(in <-chan Alias){ (<-in).Save() }"
	c := startProgram(t, map[string]string{
		"use.go":  src,
		"item.go": "package p; type Alias = *Item; type Item struct{Base}",
		"base.go": "package p; type Base struct{}; func (Base) Save(){}",
	})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "members" {
			continue
		}
		start := strings.Index(src, "Save")
		s := c.Selections[ir.SourceLocation{Path: "use.go", Span: ir.Span{Start: start, End: start + len("Save")}}]
		receiver := s.Receiver.Symbol.Anchor
		if receiver.Path != "item.go" || c.Index.Nodes[receiver].Name != "Item" || s.Receiver.Confidence != ir.Constrained ||
			len(s.Members) != 1 || s.Members[0].Path != "base.go" || !s.Members[0].Inherited {
			t.Fatalf("receiver and origin: %+v", s)
		}
		return
	}
	t.Fatal("missing members step")
}

func checkSourceMember(t *testing.T, c *compilation, path string, start int, target, owner, name string) {
	t.Helper()
	site := ir.SourceLocation{Path: path, Span: ir.Span{Start: start, End: start + len(name)}}
	sel := c.Selections[site]
	if !sel.Known || len(sel.Members) != 1 || sel.Members[0].Ref.Path != target || !sel.Members[0].Ref.IsDeclaration() || sel.Members[0].Confidence != ir.Constrained {
		t.Fatalf("%s at %+v: %+v", name, site, sel)
	}
	decls := c.Scope.Files[target].Declarations
	d := decls[sel.Members[0].Ref.Declaration]
	if d.Name != name || d.Parent < 0 || decls[d.Parent].Name != owner {
		t.Fatalf("expected %s.%s, got %+v", owner, name, d)
	}
}

func startProgram(t *testing.T, sources map[string]string) *compilation {
	t.Helper()
	return Config{Limits: ir.Limits{Entities: 100, Relations: 200, Evidence: 300}}.start(prepareProgram(t, sources))
}

func prepareProgram(t *testing.T, sources map[string]string) extension.Input {
	t.Helper()
	files := map[string]ir.Facts{}
	for path, src := range sources {
		f, err := frontend.Extract(t.Context(), path, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = f
	}
	input, _ := frontend.Prepare(ir.NewSources(ir.NewAnalysisScope(files)), ir.AnalysisPlan{})
	return input
}

// +case=An alias retains its own identity when the SDK selects a result member before dispatch.
// +link=component://docs/compiler/README.md
func TestCallableBeforeResultSelection(t *testing.T) {
	const src = "import { fetchItem } from './model'; export function run() { const load = fetchItem; load().save() }"
	const model = "export class Item { save() {} } export function fetchItem(): Item { throw 0 }"
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	site := func(token string) ir.SourceLocation {
		start := strings.LastIndex(src, token)
		return ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(token)}}
	}
	load := site("load")
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "names":
			b := c.Resolution.Names[load]
			if b.ValueSite.Path != "app.ts" || b.ValueSite.Start != strings.Index(src, "load") || len(c.Resolution.Callables) != 0 {
				t.Fatalf("local binding: %+v", b)
			}
		case "inference":
			if len(c.Calls) != 0 || len(c.Resolution.Callables) != 0 {
				t.Fatal("eager call binding")
			}
			checkSourceMember(t, c, "app.ts", site("save").Start, "model.ts", "Item", "save")
		case "calls":
			for call, expr := range c.CandidateCalls(c.Scope.Files[load.Path]) {
				if expr.NameSpan != load.Span {
					continue
				}
				if call.Callee == nil || len(call.Callee.Targets) != 1 || call.Callee.Targets[0].Path != "app.ts" || len(call.Targets) != 1 || call.Targets[0].Target.Path != "model.ts" || c.Index.Nodes[call.Targets[0].Target].Name != "fetchItem" {
					t.Fatalf("callee and function: %+v", call)
				}
				return
			}
			t.Fatal("alias call missing")
		}
	}
	t.Fatal("calls pass missing")
}

// +case=Control flow supplies reachable return operands. Inference solves the
// result only when a caller needs its type.
// +link=component://docs/compiler/analysis.md#函数摘要
func TestFunctionSummary(t *testing.T) {
	const factory = `import { Item } from "./item"
export function load() { return new Item(); return unknown() }
export function unused() { return new Item() }`
	const use = `import { load } from "./factory"; export function use() { load().save() }`
	c := startProgram(t, map[string]string{"factory.ts": factory, "use.ts": use, "item.ts": "export class Item { save() {} }"})
	token := func(src, name string) ir.Span {
		start := strings.Index(src, name)
		return ir.Span{Start: start, End: start + len(name)}
	}
	load := token(factory, "load")
	result := ir.ResultKey("factory.ts", load)
	unused := ir.ResultKey("factory.ts", token(factory, "unused"))
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "reaching definitions":
			summary := c.Index.Nodes[declarationAt(t, c.Graph, "factory.ts", load)].Summary
			if summary.Coverage() != ir.CompleteReturns || len(summary.Returns) != 1 || summary.Returns[0] != token(factory, "new Item()") || len(c.Values.Read(result)) != 0 {
				t.Fatalf("summary: %+v", summary)
			}
		case "inference":
			value, ok := c.Values.Lookup(result)
			_, used := c.Values.Lookup(unused)
			if !ok || used || len(value.Inputs) != 1 || value.Inputs[0].Span != token(factory, "new Item()") {
				t.Fatalf("demanded result: %+v, unused evaluated: %t", value, used)
			}
			types := value.Types
			selected := c.Selections[ir.SourceLocation{Path: "use.ts", Span: token(use, "save")}]
			if len(types) != 1 || types[0].Symbol.Anchor.Path != "item.ts" || len(selected.Members) != 1 || selected.Receiver.Symbol != types[0].Symbol {
				t.Fatalf("result: %+v, selection: %+v", types, selected)
			}
			return
		}
	}
	t.Fatal("inference pass missing")
}

// Tests inspect intermediate facts at every pass boundary, including within phases.
func (c *compilation) passes() []step {
	var steps []step
	for _, phase := range append(c.preparationPhases(), c.resolutionPhases()...) {
		steps = append(steps, phase.passes...)
	}
	return steps
}

// +case=Binding establishes both targets before the plan selects role precision.
// +link=component://docs/compiler/README.md#依赖发现与细化
func TestUseRefinementPasses(t *testing.T) {
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		c := startProgram(t, map[string]string{"a.go": "package p\nvar local = 0\nfunc get() int {return local + remote}", "b.go": "package p\nvar remote = 1"})
		c.Plan = Plan(level)
		var phases []string
		for _, phase := range append(c.preparationPhases(), c.resolutionPhases()...) {
			phases = append(phases, phase.name)
			if phase.name == "dependency finalization" && (len(phase.passes) != 1 || phase.passes[0].name != "finalize dependencies") {
				t.Fatalf("finalization steps: %v", phase.passes)
			}
			for _, step := range phase.passes {
				if err := step.run(t.Context()); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
			}
			if phase.name != "dependency discovery" && phase.name != "dependency refinement" {
				continue
			}
			uses := c.Uses["a.go"]
			if len(uses) != 2 {
				t.Fatal(uses)
			}
			for _, u := range uses {
				if len(u.Bindings) != 1 {
					t.Fatal(u)
				}
				b := u.Bindings[0]
				remote := b.Target.Path == "b.go"
				var want ir.Role
				wantLevel := level
				if phase.name == "dependency discovery" {
					wantLevel = analysis.O1
					if remote {
						wantLevel = analysis.O0
					}
				} else if level == analysis.O2 || remote {
					want = ir.RoleRead
				}
				if u.Level != wantLevel || u.CrossDocument != remote || b.Roles != want || len(c.Index.Occurrences) != 0 {
					t.Fatalf("%s %s: got %+v, want level %s role %d", level, phase.name, u, wantLevel, want)
				}
			}
		}
		if level == analysis.O0 {
			if !slices.Equal(phases, []string{"declaration analysis"}) {
				t.Fatal(phases)
			}
		} else if !slices.Equal(phases[len(phases)-5:], []string{"dependency preparation", "call resolution", "dependency discovery", "dependency refinement", "dependency finalization"}) {
			t.Fatal(phases)
		}
	}
}

// +case=Only a demanded callback binding consumes its expected type.
// Its method receiver and the enclosing call share one selection.
// +link=component://docs/compiler/analysis.md#上下文类型
func TestExpectedType(t *testing.T) {
	const api = `export class Item { save() {} }
export class Store { visit(cb: (item: Item) => void) {} }
export function store() { return new Store() }`
	const use = `import { store } from "./api"
export function run() {
  store().visit(used => used.save())
  store().visit(idle => {})
}`
	c := startProgram(t, map[string]string{"api.ts": api, "use.ts": use})
	token := func(name string) ir.Span {
		start := strings.Index(use, name)
		return ir.Span{Start: start, End: start + len(name)}
	}
	want := ir.ExpectedTypeKey("use.ts", token("used"))
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		load, ok := c.Values.Lookup(ir.DeclarationTypeKey("use.ts", want.Span))
		if !ok || !slices.Equal(load.Inputs, []ir.ExpressionKey{want}) {
			t.Fatalf("parameter inputs: %+v", load.Inputs)
		}
		expected := c.Values.Read(want)
		selection := c.Selections[ir.SourceLocation{Path: "use.ts", Span: token("save")}]
		if len(expected) != 1 || expected[0].Symbol.Anchor.Path != "api.ts" || len(selection.Members) != 1 || selection.Receiver.Symbol != expected[0].Symbol {
			t.Fatalf("expected type: %+v, selection: %+v", expected, selection)
		}
		if _, found := c.Values.Lookup(ir.ExpectedTypeKey("use.ts", token("idle"))); found || len(c.Calls) != 0 {
			t.Fatalf("unused parameter evaluated: %t, classified calls: %d", found, len(c.Calls))
		}
		return
	}
	t.Fatal("inference pass missing")
}

// +case=A direct load and a re-export in another document read the same
// declaration fact. Unused declarations cost no inference steps.
// +link=component://docs/compiler/analysis.md#声明类型
func TestDeclarationType(t *testing.T) {
	const lib = `import { Service } from "./model"
export const client = new Service()
export const idle = new Service()
export function local() { client.run() }`
	const app = `import { client as remote } from "./api"
import * as api from "./api"
export function use() { remote.run(); api.client.run() }`
	c := startProgram(t, map[string]string{
		"app.ts": app, "lib.ts": lib, "model.ts": "export class Service { run() {} }",
		"api.ts": `export {client} from "./lib"`,
	})
	span := func(start int, name string) ir.Span {
		return ir.Span{Start: start, End: start + len(name)}
	}
	decl := ir.DeclarationTypeKey("lib.ts", span(strings.Index(lib, "client"), "client"))
	idle := ir.DeclarationTypeKey("lib.ts", span(strings.Index(lib, "idle"), "idle"))
	uses := []ir.SourceLocation{
		{Path: "lib.ts", Span: span(strings.LastIndex(lib, "client"), "client")},
		{Path: "app.ts", Span: span(strings.LastIndex(app, "remote"), "remote")},
		{Path: "app.ts", Span: span(strings.Index(app, "api.client"), "api.client")},
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name == "names" {
			for _, at := range uses {
				if source := c.Resolution.Names[at].ValueSite; source.Path != decl.Path || source.Span != decl.Span {
					t.Fatalf("value source of %+v: %+v", at, source)
				}
			}
		}
		if step.name != "inference" {
			continue
		}
		value, ok := c.Values.Lookup(decl)
		if !ok || len(value.Types) != 1 || value.Types[0].Symbol.Anchor.Path != "model.ts" || len(value.Inputs) != 1 || value.Inputs[0].Span != span(strings.Index(lib, "new Service()"), "new Service()") {
			t.Fatalf("declaration: %+v", value)
		}
		for _, at := range uses {
			key := ir.ExpressionKey{Path: at.Path, Span: at.Span}
			use, ok := c.Values.Lookup(key)
			if !ok || !slices.Equal(use.Inputs, []ir.ExpressionKey{decl}) || len(use.Types) != 1 || !use.Types[0].SameType(value.Types[0]) {
				t.Fatalf("%v: %+v", key, use)
			}
		}
		if _, ok := c.Values.Lookup(idle); ok {
			t.Fatal("undemanded declaration evaluated")
		}
		return
	}
	t.Fatal("inference pass missing")
}

// +case=Demand one property through a spread. Sibling values and writes
// hidden by a later direct field stay outside the inference closure.
// +link=component://docs/compiler/analysis.md#对象字面量
func TestObjectPropertyDemand(t *testing.T) {
	const api = `class Row { save() {} }
export function make() {
  const row = new Row()
  return { ...missing, item: discarded, ...{item: row, idle: unused} }
}`
	const use = `import { make } from "./api"; make().item.save()`
	c := startProgram(t, map[string]string{"api.ts": api, "use.ts": use})
	site := func(src, token string) ir.Span {
		start := strings.LastIndex(src, token)
		return ir.Span{Start: start, End: start + len(token)}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		selected := c.Selections[ir.SourceLocation{Path: "use.ts", Span: site(use, "item")}]
		want := ir.ExpressionKey{Path: "api.ts", Span: site(api, "row")}
		if !selected.Known || selected.Property == nil || selected.Property.Path != want.Path || selected.Property.Key != site(api, "item") || len(selected.Members) != 0 {
			t.Fatalf("item selection: %+v", selected)
		}
		value, ok := c.Values.Lookup(ir.ExpressionKey{Path: "use.ts", Span: site(use, "make().item")})
		if !ok || len(value.Types) != 1 || !slices.Contains(value.Inputs, want) {
			t.Fatalf("projected value: %+v", value)
		}
		for _, token := range []string{"missing", "discarded", "unused"} {
			if _, ok := c.Values.Lookup(ir.ExpressionKey{Path: "api.ts", Span: site(api, token)}); ok {
				t.Fatalf("evaluated %s", token)
			}
		}
		return
	}
	t.Fatal("inference pass missing")
}

// +case=Conditional copies preserve only the reachable writers of a key.
// The enclosing object is a single receiver even when its field has two origins.
// +link=component://docs/compiler/analysis.md#成员值流
func TestReceiverOrigins(t *testing.T) {
	const api = `class Row { save() {} }
export function get(flag:boolean) {
    const first = new Row(), second = new Row()
    return {...unknown, item:first, ...(flag?{item:second, idle:unused}:{})}
}`
	const use = `import {get} from "./api"; get(true).item.save()`
	c := startProgram(t, map[string]string{"api.ts": api, "use.ts": use})
	key := func(path, src, token string) ir.ExpressionKey {
		start := strings.LastIndex(src, token)
		return ir.ExpressionKey{Path: path, Span: ir.Span{Start: start, End: start + len(token)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		site := key("use.ts", use, "item")
		selected := c.Selections[ir.SourceLocation{Path: site.Path, Span: site.Span}]
		if !selected.Known || len(selected.Parts) != 2 || selected.Receiver.Compound != nil || selected.PartsKind() != ir.Union {
			t.Fatalf("selected writers: %+v", selected)
		}
		v, ok := c.Values.Lookup(key("use.ts", use, "get(true).item"))
		for _, name := range []string{"first", "second"} {
			if !ok || !slices.Contains(v.Inputs, key("api.ts", api, name)) {
				t.Errorf("missing %s from %v", name, v.Inputs)
			}
		}
		for _, name := range []string{"unknown", "unused"} {
			if _, ok := c.Values.Lookup(key("api.ts", api, name)); ok {
				t.Errorf("evaluated %s", name)
			}
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=An object method and its arrow share the contextual receiver before dispatch.
// +link=component://docs/compiler/analysis.md#接收者绑定
func TestReceiverBindingInputs(t *testing.T) {
	const method = `run(){this.save();return ()=>this.save()}`
	const literal = `{...seed,` + method + `}`
	const src = `import { Job } from "./job"
export function build(seed:Omit<Job,"run">):Job {return ` + literal + `}`
	c := startProgram(t, map[string]string{"app.ts": src, "job.ts": `export interface Job {save():void; run():void}`})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		if len(c.Calls) != 0 {
			t.Fatal("calls bound before inference")
		}
		for _, offset := range []int{strings.Index(src, "this.save"), strings.LastIndex(src, "this.save")} {
			checkSourceMember(t, c, "app.ts", offset+len("this."), "job.ts", "Job", "save")
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=The expected type of a literal depends on the bound, not its own
// inferred type. An async return or assignment can feed the same parameter.
// +link=component://docs/compiler/analysis.md#上下文类型
func TestCallbackContextInputs(t *testing.T) {
	const api = `export class Row { save() {} }
export type Handler = (x:Row)=>void
export interface Task { run: Handler }
export function use<T extends Task>(task:T):T { return task }
export function create(build:()=>Promise<Handler>) {}`
	const use = `import { Handler, Task, use, create } from "./api"
export function run(callback:Handler, task:Task) {
 const fn = task.run ?? (fallback => fallback.save())
 callback = assigned => assigned.save()
 create(async () => returned => returned.save())
 use({run: bounded => bounded.save()})
}`
	c := startProgram(t, map[string]string{"api.ts": api, "use.ts": use})
	token := func(text string) ir.Span {
		start := strings.Index(use, text)
		if start < 0 {
			t.Fatal(text)
		}
		return ir.Span{Start: start, End: start + len(text)}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		for _, name := range []string{"assigned", "returned", "bounded", "fallback"} {
			key := ir.ExpectedTypeKey("use.ts", token(name))
			expected := c.Values.Read(key)
			if len(expected) != 1 || expected[0].Symbol.Anchor.Path != "api.ts" || len(expected[0].Layers) != 0 {
				t.Fatalf("%s: %+v", name, expected)
			}
		}
		start := strings.Index(api, "use<")
		param := ir.TypeParameter{Owner: ir.SourceLocation{Path: "api.ts", Span: ir.Span{Start: start, End: start + len("use")}}}
		for _, tc := range []struct {
			expression string
			input      ir.ExpressionKey
		}{
			{"assigned => assigned.save()", ir.DeclarationTypeKey("use.ts", token("callback"))},
			{"returned => returned.save()", ir.ExpectedTypeKey("use.ts", token("async () => returned => returned.save()"))},
			{"{run: bounded => bounded.save()}", param.BoundKey()},
			{"(fallback => fallback.save())", ir.ExpressionKey{Path: "use.ts", Span: token("task.run")}},
		} {
			key := ir.ExpectedTypeKey("use.ts", token(tc.expression))
			value, ok := c.Values.Lookup(key)
			if !ok || !slices.Contains(value.Inputs, tc.input) {
				t.Fatalf("%s: expected input %+v, got %+v", tc.expression, tc.input, value.Inputs)
			}
			for _, input := range value.Inputs {
				if input.Path == key.Path && (input.Role == ir.TypeArgument || input.Span == key.Span) {
					t.Fatalf("%s: depends on own argument %+v", tc.expression, input)
				}
			}
		}
		return
	}
	t.Fatal("inference pass missing")
}

func inferDeclarationContext(t *testing.T, src, root string, env *pkg.TypeScriptDeclarations) *compilation {
	t.Helper()
	f, err := frontend.Extract(t.Context(), "use.ts", []byte(src), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"use.ts": f})
	scope.Resolution.Components = map[string]pkg.Component{root: {Root: root, TypeScriptDeclarations: env}}
	input, _ := frontend.Prepare(ir.NewSources(scope), ir.AnalysisPlan{})
	c := Config{Limits: ir.Limits{Entities: 100, Relations: 200, Evidence: 300}}.start(input)
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name == "inference" {
			break
		}
	}
	return c
}

// +case=The result references its application before the callback requests
// the selected signature. A callback must never infer its own input.
// +link=component://docs/frontend/typescript.md#声明环境
func TestIndexedDeclarationOperand(t *testing.T) {
	const src = `class Source {send(text:string){}}
export function run(owner:Source){select(owner,"send").handle(value=>value.trim())}`
	c := inferDeclarationContext(t, src, ".", &pkg.TypeScriptDeclarations{
		Globals: map[string]pkg.DeclarationBinding{"select": {Value: "?", Call: "channel", IndexedResult: true}},
		Types: map[string]pkg.DeclarationMembers{"channel": {
			Methods:    map[string]string{"handle": "this"},
			Parameters: map[string][]pkg.DeclarationParameter{"handle": {{Type: "?", ReceiverArgument: true}}},
		}},
	})
	at := func(text string) ir.Span {
		start := strings.Index(src, text)
		return ir.Span{Start: start, End: start + len(text)}
	}
	site := ir.ExpressionKey{Path: "use.ts", Span: at(`select(owner,"send")`)}
	result := c.Values.Read(site)
	if len(result) != 1 || result[0].Application.Span != site.Span || len(result[0].Operands) != 0 {
		t.Fatalf("result: %+v", result)
	}
	slot := site
	slot.Role = ir.TypeArgument
	value, ok := c.Values.Lookup(slot)
	owner := strings.LastIndex(src, "owner")
	input := ir.ExpressionKey{Path: site.Path, Span: ir.Span{Start: owner, End: owner + len("owner")}}
	if !ok || !slices.Contains(value.Inputs, input) {
		t.Fatalf("slot inputs: %+v", value.Inputs)
	}
	context, ok := c.Values.Lookup(ir.ExpectedTypeKey(site.Path, at("value=>value.trim()")))
	if !ok || !slices.Contains(context.Inputs, slot) {
		t.Fatalf("callback inputs: %+v", context.Inputs)
	}
	if got := c.Values.Read(ir.ExpectedTypeKey(site.Path, at("value"))); len(got) != 1 || got[0].Intrinsic != ir.String {
		t.Fatalf("parameter: %+v", got)
	}
}

// +case=An external callback parameter consumes its expected signature,
// including nullability, without reading the implementing expression.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationCallbackInputs(t *testing.T) {
	const src = "start({ run: input => input?.trim() })"
	c := inferDeclarationContext(t, src, ".", &pkg.TypeScriptDeclarations{
		Globals: map[string]pkg.DeclarationBinding{"start": {Call: "?", Parameters: []pkg.DeclarationParameter{{Type: "task"}}}},
		Types: map[string]pkg.DeclarationMembers{"task": {
			Methods:    map[string]string{"run": "?"},
			Parameters: map[string][]pkg.DeclarationParameter{"run": {{Type: "string", Nullable: true}}},
		}},
	})
	expected := func(text string) ir.ExpressionKey {
		start := strings.Index(src, text)
		return ir.ExpectedTypeKey("use.ts", ir.Span{Start: start, End: start + len(text)})
	}
	key := expected("input")
	got := c.Values.Read(key)
	if len(got) != 1 || got[0].Intrinsic != ir.String || !got[0].Nullable {
		t.Fatalf("input: %+v", got)
	}
	callback := expected("input => input?.trim()")
	value, ok := c.Values.Lookup(key)
	if !ok || !slices.Contains(value.Inputs, callback) {
		t.Fatalf("inputs: %+v", value.Inputs)
	}
}

// +case=The SDK declares JSON.parse as returning any, with or without a
// reviver. Only the call is builtin. A typed shadow has its own target.
// +link=component://docs/compiler/analysis.md#索引签名
func TestDecodedDataOperands(t *testing.T) {
	const src = `import {Decoder} from "./decoder"
export function read(raw:string) {
  const data = JSON.parse(raw)
  const other = JSON.parse(raw, (k, v) => v)
  return [data.items[0].key, other.items.key]
}
export function custom(raw:string, JSON:Decoder) {
  return JSON.parse(raw)
}`
	c := startProgram(t, map[string]string{"use.ts": src, "decoder.ts": "export class Decoder { parse(raw:string):string {return raw} }"})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "inference":
			for _, text := range []string{"JSON.parse(raw)", "JSON.parse(raw, (k, v) => v)", "data.items", "data.items[0]", "data.items[0].key", "other.items", "other.items.key"} {
				start := strings.Index(src, text)
				site := ir.ExpressionKey{Path: "use.ts", Span: ir.Span{Start: start, End: start + len(text)}}
				if values := c.Values.Read(site); len(values) != 0 {
					t.Errorf("%s: unexpected type %+v", text, values)
				}
			}
			checkSourceMember(t, c, "use.ts", strings.LastIndex(src, "parse"), "decoder.ts", "Decoder", "parse")
		case "discover uses":
			findings := slices.Collect(c.Findings())
			var builtins, dynamic, custom int
			for _, u := range c.Uses["use.ts"] {
				name, _, span := u.Syntax(c.Scope.Files["use.ts"])
				switch {
				case u.Form == pkg.Calls && name == "parse":
					if span.Start == strings.LastIndex(src, "JSON.parse") {
						custom++
						if u.Origin != pkg.OriginRepository || u.Status != pkg.StatusResolved || len(u.Bindings) != 1 || u.Bindings[0].Target.Path != "decoder.ts" {
							t.Fatal("typed parse", u)
						}
					} else {
						builtins++
						if u.Origin != pkg.OriginBuiltin || u.Status != pkg.StatusResolved || len(u.Bindings) != 0 {
							t.Fatal("standard parse", u)
						}
					}
				case name == "items" || name == "key":
					dynamic++
					if u.Form != ir.NameUse || u.Origin != pkg.OriginUnknown || u.Status != pkg.StatusDynamic || len(u.Bindings) != 0 || u.FindingID == 0 || findings[u.FindingID-1].Code != "dynamic_reference" {
						t.Fatalf("%s at %v: %+v", name, span, u)
					}
				}
			}
			if builtins != 2 || dynamic != 4 || custom != 1 {
				t.Fatalf("builtin calls %d, dynamic reads %d, custom calls %d", builtins, dynamic, custom)
			}
			return
		}
	}
	t.Fatal("missing use discovery")
}

// +case=Read the requested argument at its type application. A pending
// sibling slot must not prevent projection or become a solver input.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationReceiverInputs(t *testing.T) {
	const src = "function run(p:Pair<Missing,string>){p.item.trim()}"
	c := inferDeclarationContext(t, src, ".", &pkg.TypeScriptDeclarations{
		Globals: map[string]pkg.DeclarationBinding{"Pair": {Type: "pair"}},
		Types:   map[string]pkg.DeclarationMembers{"pair": {Properties: map[string]string{"item": "?"}, ReceiverResults: map[string]pkg.DeclarationProjection{"item": {TypeParameter: 2}}}},
	})
	at := func(text string) ir.Span {
		start := strings.Index(src, text)
		return ir.Span{Start: start, End: start + len(text)}
	}
	input := c.Values.Read(ir.ExpressionKey{Path: "use.ts", Span: ir.Span{Start: at("p.item").Start, End: at("p.item").Start + 1}})
	if len(input) != 1 || input[0].Application.Path != "use.ts" {
		t.Fatal(input)
	}
	slot := ir.ExpressionKey{Path: "use.ts", Span: input[0].Application.Span, Role: ir.TypeArgument, Slot: 1}
	field, ok := c.Values.Lookup(ir.ExpressionKey{Path: "use.ts", Span: at("p.item")})
	if !ok || len(field.Types) != 1 || field.Types[0].Intrinsic != ir.String || !slices.Contains(field.Inputs, slot) {
		t.Fatalf("field %+v slot %+v", field, slot)
	}
	slot.Slot = 0
	if slices.Contains(field.Inputs, slot) {
		t.Fatal("unrelated slot", field.Inputs)
	}
}

// +case=The Go frontend binds lexical parameter slots before projection.
// The signature preserves the application document and original operand order.
// +link=component://docs/compiler/analysis.md#泛型实例化
func TestGoGenericFieldSlots(t *testing.T) {
	c := startProgram(t, map[string]string{
		"pair.go":    "package p; type Pair[A,B any] struct{Item B}",
		"factory.go": "package p; type Row struct{}; type Note struct{}; func Make() Pair[Row,Note]{panic(0)}",
	})
	var owner ir.SourceLocation
	var field *golang.GoType
	for _, d := range c.Scope.Files["pair.go"].Declarations {
		switch d.Name {
		case "Pair":
			owner = ir.SourceLocation{Path: "pair.go", Span: d.NameSpan}
		case "Item":
			field = d.Extension.(*golang.GoType)
		}
	}
	if field == nil || field.Parameter == nil || *field.Parameter != (ir.TypeParameter{Owner: owner, Slot: 1}) {
		t.Fatalf("field slot: %+v", field)
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "signatures" {
			continue
		}
		result := declaredSignature(t, c.Graph, "factory.go", "Make").Result(0).Structural
		args := result.Shape.(*golang.GoType).Arguments
		if result.Path != "factory.go" || len(args) != 2 || args[0].Name != "Row" || args[1].Name != "Note" {
			t.Fatalf("application: %s %+v", result.Path, args)
		}
		return
	}
	t.Fatal("missing Make signature")
}

// +case=Compiler evidence reaches ordinary member selection before reference
// binding, without publishing a declaration or trusting extra keys.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestReceiverEvidenceBeforeReferences(t *testing.T) {
	const source = "export function use(x: any) { x.trim(); x.missing(); }"
	const local = "class Local { trim() {} } export function run(x: Local) { x.trim() }"
	c := startProgram(t, map[string]string{"a.ts": local, "b.tsx": source, "unrelated.js": "obj.trim()"})
	var units [][]string
	for _, u := range c.units {
		units = append(units, u.Paths)
	}
	if !reflect.DeepEqual(units, [][]string{{"a.ts", "b.tsx", "unrelated.js"}}) {
		t.Fatalf("compiler units: %v", units)
	}
	calls := 0
	c.Scope.Resolution.Components = map[string]pkg.Component{".": {Root: ".", TypeScriptProvider: func(ctx context.Context, project pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
		calls++
		sources := project.Sources
		if len(sources) != 3 || sources["a.ts"] != local || sources["b.tsx"] != source || sources["unrelated.js"] != "obj.trim()" || len(sites) != 4 {
			t.Fatalf("wrong project or sites %v %v", sources, sites)
		}
		if len(c.Calls["a.ts"]) != 0 {
			t.Fatal("provider ran after call binding")
		}
		out := map[pkg.MemberSite]pkg.ReceiverType{}
		for _, s := range sites {
			text := sources[s.Path]
			if s.Path == "unrelated.js" {
				if s.Name != "trim" || text[s.ReceiverStartByte:s.ReceiverEndByte] != "obj" || text[s.StartByte:s.EndByte] != "trim" {
					t.Fatalf("wrong JavaScript site %+v", s)
				}
				continue
			}
			if text[s.StartByte:s.EndByte] != s.Name || text[s.ReceiverStartByte:s.ReceiverEndByte] != "x" {
				t.Fatalf("wrong byte ranges %+v", s)
			}
			if s.Path == "a.ts" {
				start := strings.Index(local, "trim")
				out[s] = pkg.ReceiverType{Member: pkg.Location{Path: s.Path, StartByte: start, EndByte: start + 4}, Method: true}
				continue
			}
			if s.Name == "trim" {
				out[s] = pkg.ReceiverType{Builtin: "string"}
			} else {
				out[s] = pkg.ReceiverType{Builtin: "arbitrary"}
			}
			s.Path = "a.ts"
			out[s] = pkg.ReceiverType{Builtin: "number"}
		}
		return out, nil
	}}}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "inference" {
			continue
		}
		// A declaration proof needs no receiver task. Only the builtin
		// receiver has a value. An unsupported proof stays unobserved.
		if c.Values.Len() != 1 {
			t.Fatalf("expected only the provider's builtin receiver, got %d expression facts", c.Values.Len())
		}
		start := strings.LastIndex(local, "trim")
		selected := c.Selections[ir.SourceLocation{Path: "a.ts", Span: ir.Span{Start: start, End: start + 4}}]
		if !selected.Known || len(selected.Members) != 1 || len(c.Calls["a.ts"]) != 0 {
			t.Fatalf("expected SDK selection before call binding, got %+v", selected)
		}
		at := strings.Index(source, "x.trim")
		key := ir.ExpressionKey{Path: "b.tsx", Span: ir.Span{Start: at, End: at + 1}}
		got := c.Values.Read(key)
		s := c.Selections[ir.SourceLocation{Path: key.Path, Span: ir.Span{Start: at + 2, End: at + 6}}]
		if len(got) != 1 || got[0].Intrinsic != ir.String || !s.ExternalCallable || len(s.Members) != 0 {
			t.Fatalf("receiver %v selection %+v", got, s)
		}
	}
	localCalls, remoteCalls := callUses(c.Graph, "a.ts"), callUses(c.Graph, "b.tsx")
	if calls != 1 || len(localCalls) == 0 || len(remoteCalls) == 0 || len(localCalls[0].Bindings) != 1 || len(remoteCalls[0].Bindings) != 0 {
		t.Fatalf("provider calls=%d local=%+v remote=%+v", calls, localCalls, remoteCalls)
	}
}

// +case=An impossible receive has a known empty selection before call binding.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoProjectionEvidence(t *testing.T) {
	const src = "package p; func use(s chan<- Item){v:=<-s; v.Save(); u:=<-unknown(); u.Save()}"
	c := startProgram(t, map[string]string{"use.go": src, "item.go": "package p;type Item struct{};func(Item) Save(){}"})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "members" {
			continue
		}
		for start, known := range map[int]bool{strings.Index(src, "Save"): true, strings.LastIndex(src, "Save"): false} {
			s := c.Selections[ir.SourceLocation{Path: "use.go", Span: ir.Span{Start: start, End: start + 4}}]
			if s.Known != known || len(s.Members) != 0 {
				t.Fatalf("at %d want known=%v, got %+v", start, known, s)
			}
		}
		return
	}
	t.Fatal("missing members step")
}

// +case=A fresh language unit owns its package views. Reuse the same
// source positions in concurrent compilations to expose shared SDK state.
func TestGoSDKPackageViews(t *testing.T) {
	for _, name := range []string{"Left", "Right"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := "package p;func Use(){" + name + "(); OnlyTest()}"
			c := startProgram(t, map[string]string{"api.go": "package p;func " + name + "(){}", "use.go": src, "api_test.go": "package p;func OnlyTest(){};func Verify(){" + name + "();OnlyTest()}"})
			for _, step := range c.passes() {
				if err := step.run(t.Context()); err != nil {
					t.Fatal(err)
				}
				if step.name != "calls" {
					continue
				}
				prod, test := c.Calls["use.go"], c.Calls["api_test.go"]
				if len(prod) != 2 || len(test) != 2 || len(prod[0].Targets) != 1 || len(prod[1].Targets) != 0 || len(test[0].Targets) != 1 || len(test[1].Targets) != 1 || test[1].Targets[0].Target.Path != "api_test.go" {
					t.Fatal(prod, test)
				}
				return
			}
			t.Fatal("missing calls")
		})
	}
}

// +case=A provider can answer reads alone. A contract proof must agree
// with the binder on the method, document and exact name token.
func TestTypeScriptContractBatch(t *testing.T) {
	const api = "export interface Sink { take():void } export interface Other { take():void }"
	const src = "import {Sink} from './api'; class Impl implements Sink { take(){} } export function f(x:any){x.trim()}"
	for _, mode := range []string{"omit", "wrong-member", "wrong-document", "wrong-kind", "checked"} {
		t.Run(mode, func(t *testing.T) {
			c := startProgram(t, map[string]string{"api.ts": api, "use.tsx": src})
			calls := 0
			c.Scope.Resolution.Components = map[string]pkg.Component{".": {Root: ".", TypeScriptProvider: func(_ context.Context, project pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
				calls++
				if len(sites) != 2 || len(project.Sources) != 2 {
					t.Fatalf("unexpected batch %v", sites)
				}
				out := map[pkg.MemberSite]pkg.ReceiverType{}
				for _, site := range sites {
					receiver := src[site.ReceiverStartByte:site.ReceiverEndByte]
					switch {
					case site.Name == "trim" && receiver == "x":
						out[site] = pkg.ReceiverType{Builtin: "string"}
					case site.Name == "take" && receiver == "Sink" && site.StartByte == strings.Index(src, "take"):
						if mode == "omit" {
							continue
						}
						path, start := "api.ts", strings.Index(api, "take")
						if mode == "wrong-member" {
							start = strings.LastIndex(api, "take")
						}
						if mode == "wrong-document" {
							path = "use.tsx"
						}
						out[site] = pkg.ReceiverType{Method: mode != "wrong-kind", Member: pkg.Location{Path: path, StartByte: start, EndByte: start + 4}}
					default:
						t.Fatalf("unexpected site %+v", site)
					}
				}
				return out, nil
			}}}
			for _, step := range c.passes() {
				if err := step.run(t.Context()); err != nil {
					t.Fatal(step.name, err)
				}
				if step.name != "inference" {
					continue
				}
				methods, types := 0, 0
				for _, e := range c.Index.Edges {
					if e.RelationKind == pkg.Implements {
						if c.Index.Nodes[e.Source].NodeKind == pkg.Method {
							methods++
						} else {
							types++
						}
					}
				}
				want := 0
				if mode == "checked" {
					want = 1
				}
				if types != 1 || methods != want || c.Values.Len() != 1 {
					t.Fatalf("type edges=%d method edges=%d receiver values=%d", types, methods, c.Values.Len())
				}
				pos := strings.Index(src, "trim")
				if !c.Selections[ir.SourceLocation{Path: "use.tsx", Span: ir.Span{Start: pos, End: pos + 4}}].ExternalCallable {
					t.Fatal("lost ordinary query")
				}
			}
			if calls != 1 {
				t.Fatalf("got %d provider calls", calls)
			}
		})
	}
}

// +case=Local annotations and imported heritage clauses retain both exact declaration proofs.
// +link=component://docs/ir/README.md#声明与符号身份
func TestMergedInterfaceUses(t *testing.T) {
	c := startProgram(t, map[string]string{
		"item.ts": "export interface Item {title:string}; export interface Item {id:number}; function local(x:Item){}",
		"app.ts":  "import {Item} from './item'; export interface Row extends Item {}",
	})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}
	for path, form := range map[string]pkg.RelationKind{"item.ts": pkg.UsesType, "app.ts": pkg.Extends} {
		count := 0
		for _, u := range c.Uses[path] {
			if u.Form != form {
				continue
			}
			count++
			if u.Status != pkg.StatusResolved || len(u.Bindings) != 2 || u.Bindings[0].Target == u.Bindings[1].Target {
				t.Fatalf("%s: %+v", path, u)
			}
			for _, b := range u.Bindings {
				if b.Confidence != ir.Exact || b.Roles != ir.RoleType || b.Target.Path != "item.ts" || len(c.Index.SymbolOf(b.Target).Declarations) != 2 {
					t.Fatalf("%s: %+v", path, b)
				}
			}
		}
		if count != 1 {
			t.Fatalf("%s: expected one %s, got %+v", path, form, c.Uses[path])
		}
	}
}

func importTargets(x *ir.Index, source ir.Ref) []ir.Ref {
	var targets []ir.Ref
	for _, e := range x.Edges {
		if e.RelationKind == pkg.Imports && e.Source == source {
			targets = append(targets, e.Target)
		}
	}
	return targets
}

func calleeForTest(t *testing.T, g *ir.Graph, path, name string) *ir.ReferenceBinding {
	t.Helper()
	for _, call := range g.Scope.Files[path].Calls {
		if call.Name == name {
			return g.CalleeBinding(path, call)
		}
	}
	t.Fatalf("%s: missing call to %s", path, name)
	return nil
}
