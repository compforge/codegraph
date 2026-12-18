package compiler

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/compiler/pass"
	"github.com/compforge/codegraph/internal/language"
	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

// +case=An interface argument adds a possible target only after calls bind. Projection preserves both proofs.
// +link=component://docs/compiler.md
func TestSemanticGraphPasses(t *testing.T) {
	for _, level := range []pkg.AnalysisLevel{pkg.O2, pkg.O1} {
		t.Run(string(level), func(t *testing.T) {
			checkSemanticGraphPasses(t, Plan(level))
		})
	}
}

func checkSemanticGraphPasses(t *testing.T, plan semantic.AnalysisPlan) {
	ctx := t.Context()
	files := map[string]semantic.Facts{}
	for path, src := range map[string]string{
		"api.go":    "package p\ntype Sink interface { Send() }\nfunc Run(s Sink){s.Send()}",
		"client.go": "package p\ntype Client struct{}\nfunc (Client) Send(){}\ntype ID int\nfunc Input() int{return 1}\nfunc Start(){Run(Client{}); _=ID(Input())}",
	} {
		f, err := language.Extract(ctx, path, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = f
	}
	scope, _ := language.Prepare(semantic.NewBuildScope(files, ""), plan)
	c := Config{Lookup: language.Lookup, Plan: plan, Limits: semantic.Limits{Entities: 100, Relations: 200, Evidence: 300}}.start(scope)
	var projected bool
	for _, p := range c.passes() {
		if err := p.run(ctx); err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		if p.name != "projection" {
			for _, e := range c.Index.Edges {
				if e.Kind == pkg.Calls {
					t.Fatalf("%s published a call prematurely", p.name)
				}
			}
		}
		switch p.name {
		case "references":
			var conversions int
			for _, b := range c.Bindings {
				if b.Operation == semantic.TypeConversion {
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
			if len(c.Arguments) != 0 {
				t.Fatal("arguments inferred before their pass")
			}
		case "arguments":
			if len(c.Arguments) != 1 {
				t.Fatalf("arguments: %v", c.Arguments)
			}
			a := c.Arguments[0]
			if a.Slot != 0 || a.Site.Path != "client.go" || c.Index.Entities[a.ParameterType].Name != "Sink" || c.Index.Entities[a.ArgumentType].Name != "Client" {
				t.Fatal(a)
			}
		case "dispatch":
			got := c.Calls["api.go"][0].Targets
			if len(got) != 2 || got[1].Target.Path != "client.go" || got[1].Confidence != semantic.Speculative || got[1].Location == nil || *got[1].Location != c.Arguments[0].Site {
				t.Fatalf("dispatch: %v", got)
			}
		case "discover uses":
			var found bool
			for _, u := range c.Uses["api.go"] {
				if u.Form == pkg.Calls && len(u.Bindings) == 2 && u.Bindings[1].Roles == semantic.RoleCall {
					found = true
				}
			}
			if !found {
				t.Fatal("use lost the interface or the implementation")
			}
		case "projection":
			for _, u := range c.Index.Occurrences["api.go"] {
				if u.Kind != pkg.Calls {
					continue
				}
				if len(u.Edges) != 2 {
					t.Fatalf("wrong projection: %v", u)
				}
				for _, id := range u.Edges {
					if c.Index.Edges[id].Kind != pkg.Calls {
						t.Fatal("use points at an unrelated edge")
					}
				}
				projected = true
			}
		}
	}
	if !projected {
		t.Fatal("missing call projection")
	}
}

// +case=An extra call proof is charged before it can change the graph.
func TestProofBudgetAcrossPasses(t *testing.T) {
	f := semantic.Facts{Path: "a", References: []semantic.Reference{{Kind: semantic.CallTargetUse}}, Calls: []semantic.Call{{}}}
	graph := semantic.NewGraph(semantic.NewBuildScope(map[string]semantic.Facts{"a": f}, ""), semantic.Limits{})
	target := semantic.DocumentRef("b")
	if err := graph.Bind(f, 0, semantic.ReferenceBinding{Targets: []semantic.BindingTarget{{Ref: target}}}, 1); err != nil {
		t.Fatal(err)
	}
	if err := graph.Classify(t.Context()); err != nil {
		t.Fatal(err)
	}
	site := &graph.Calls["a"][0]
	if err := graph.BindCall(site, 1, semantic.UseBinding{Target: target}); err != semantic.ErrEvidenceLimit || len(site.Targets) != 0 {
		t.Fatal(site, err)
	}
}

// +case=A candidate call does not explain a missing name binding. Suppress only duplicate diagnostics.
func TestCallAndReferenceGaps(t *testing.T) {
	token := semantic.Span{Start: 2, End: 5}
	f := semantic.Facts{Path: "a", References: []semantic.Reference{{Name: "run", Kind: semantic.CallTargetUse, Span: token, Owner: -1}}, Calls: []semantic.Call{{Name: "run", NameSpan: token, Span: semantic.Span{Start: 0, End: 7}}}}
	for _, candidate := range []bool{true, false} {
		g := semantic.NewGraph(semantic.NewBuildScope(map[string]semantic.Facts{"a": f}, ""), semantic.Limits{})
		if err := g.Bind(f, 0, semantic.ReferenceBinding{Reason: "member_not_bound"}, 2); err != nil {
			t.Fatal(err)
		}
		if err := g.Classify(t.Context()); err != nil {
			t.Fatal(err)
		}
		site := &g.Calls["a"][0]
		want := "dynamic_call"
		if candidate {
			if err := g.BindCall(site, 2, semantic.UseBinding{Target: semantic.DocumentRef("b"), Confidence: semantic.Speculative}); err != nil {
				t.Fatal(err)
			}
			want = "unresolved_reference"
		} else {
			site.Gap = want
		}
		if err := g.DiscoverUses(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(g.Gaps) != 1 || g.Gaps[0].Code != want {
			t.Fatalf("candidate=%v got %v", candidate, g.Gaps)
		}
	}
}

// +case=An unresolved composite key may still be a value expression. Only a proven field is a write.
func TestCompositeKeyNeedsBinding(t *testing.T) {
	f := semantic.Facts{Path: "a.go", Language: "go", References: []semantic.Reference{{Kind: semantic.CompositeKeyUse, Name: "Key", Owner: -1}}}
	scope := semantic.NewBuildScope(map[string]semantic.Facts{f.Path: f}, "")
	for _, resolved := range []bool{false, true} {
		g := semantic.NewGraph(scope, semantic.Limits{})
		b := semantic.ReferenceBinding{Operation: pkg.Writes, Basis: "composite_field"}
		want := pkg.Reads
		if resolved {
			b.Targets = []semantic.BindingTarget{{Ref: semantic.DeclarationRef("type.go", 0), Confidence: semantic.Constrained}}
			want = pkg.Writes
		}
		if err := g.Bind(f, 0, b, 1); err != nil {
			t.Fatal(err)
		}
		if err := g.DiscoverUses(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := g.Project(t.Context()); err != nil {
			t.Fatal(err)
		}
		if ops := g.Index.Occurrences[f.Path]; len(ops) != 1 || ops[0].Kind != want {
			t.Fatalf("resolved=%v occurrences=%v", resolved, ops)
		}
	}
}

// +case=The JS importer runs before the TS re-export, yet both see the complete module graph.
// +link=component://docs/compiler.md
func TestModuleTargetsAcrossLanguages(t *testing.T) {
	files := map[string]semantic.Facts{}
	for path, src := range map[string]string{
		"app.js":    "import { run } from './bridge'; export function start(){ run() }",
		"bridge.ts": "export { run } from './impl'",
		"impl.tsx":  "export function run() {}",
	} {
		f, err := language.Extract(t.Context(), path, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = f
	}
	scope, _ := language.Prepare(semantic.NewBuildScope(files, ""), semantic.AnalysisPlan{})
	c := Config{Lookup: language.Lookup, Limits: semantic.Limits{Entities: 100, Relations: 200, Evidence: 300}}.start(scope)
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "module targets":
			for path, want := range map[string]string{"app.js": "bridge.ts", "bridge.ts": "impl.tsx"} {
				f := files[path]
				if len(f.Imports) != 1 {
					t.Fatalf("%s: %v", path, f.Imports)
				}
				match := c.Index.Modules[f.Imports[0].Key(path)]
				if !slices.Equal(match.Documents, []string{want}) {
					t.Fatalf("%s: %+v", path, match)
				}
			}
			if len(c.Index.ImportTargets(semantic.DocumentRef("app.js"))) != 0 {
				t.Fatal("module resolution already published an import")
			}
		case "exports":
			if len(c.ExportRules) == 0 || len(c.Index.Exports) != 0 {
				t.Fatalf("expected unlinked rules: %+v", c.ExportRules)
			}
		case "link exports":
			b := c.Index.Exports[semantic.ExportKey{Path: "bridge.ts", Name: "run"}]
			if len(b.Items) != 1 || b.Items[0].Ref != semantic.ImportItemRef("bridge.ts", 0, 0) || len(b.Values) != 1 || b.Values[0].Path != "impl.tsx" || !slices.Equal(b.Declarations, b.Values) {
				t.Fatalf("navigation and terminal: %+v", b)
			}
			if len(c.Index.BoundImports) != 0 || len(c.Index.ImportTargets(semantic.DocumentRef("app.js"))) != 0 {
				t.Fatal("linking already published an import")
			}
		case "imports":
			b := c.Index.BoundImports[semantic.ImportItemRef("app.js", 0, 0)]
			if len(b.Items) != 1 || b.Items[0].Ref != semantic.ImportItemRef("bridge.ts", 0, 0) || len(b.Values) != 1 || b.Values[0].Path != "impl.tsx" || len(c.Names) != 0 {
				t.Fatalf("expected bound item before name resolution: %+v", b)
			}
		case "calls":
			sites := c.Calls["app.js"]
			if len(sites) != 1 || len(sites[0].Targets) != 1 || sites[0].Targets[0].Target.Path != "impl.tsx" {
				t.Fatalf("call did not follow re-export: %+v", sites)
			}
		}
	}
}

// +case=Each built-in declares the passes it participates in before any files are bound.
func TestLanguagePassPlans(t *testing.T) {
	shared := []pass.ID{pass.ModuleTargets, pass.Exports, pass.Imports, pass.Heritage, pass.Names, pass.Callables, pass.References, pass.Calls}
	python := []pass.ID{pass.ControlFlow, pass.ReachingDefinitions, pass.ModuleTargets, pass.Exports, pass.Imports, pass.Heritage, pass.Names, pass.Callables, pass.GuardOperands, pass.TypeNarrowing, pass.Inference, pass.References, pass.Calls}
	typed := []pass.ID{pass.ControlFlow, pass.ReachingDefinitions, pass.ModuleTargets, pass.Exports, pass.Imports, pass.Heritage, pass.Contracts, pass.Names, pass.Signatures, pass.Callables, pass.GuardOperands, pass.TypeNarrowing, pass.Inference, pass.References, pass.Calls}
	for lang, want := range map[string][]pass.ID{
		"go":         {pass.Imports, pass.Receivers, pass.Heritage, pass.Contracts, pass.Names, pass.Signatures, pass.Callables, pass.Inference, pass.Members, pass.References, pass.Calls, pass.Arguments, pass.Dispatch, pass.TypeRoles},
		"python":     python,
		"javascript": shared,
		"typescript": typed,
		"tsx":        typed,
		"gomod":      nil,
	} {
		adapter := language.Lookup(lang)
		var got []pass.ID
		for _, step := range (&compilation{Graph: &semantic.Graph{}, units: []languageUnit{{name: lang, adapter: adapter}}}).passes() {
			id := step.name
			if id == pass.TypeRoles && lang != "go" {
				t.Fatalf("unregistered pass in %s plan", lang)
			}
			if adapter.Passes[id] != nil {
				got = append(got, id)
			}
		}
		if !slices.Equal(got, want) || len(got) != len(adapter.Passes) {
			t.Errorf("%s registered %d, ran in order %v, want %v", lang, len(adapter.Passes), got, want)
		}
	}
}

// +case=The value of a lexical alias is known before references and calls bind.
// +link=component://docs/compiler.md
func TestReceiverValueFeedsBindingAndCalls(t *testing.T) {
	const src = "import { Client } from './client'; export function run(client: Client) { const alias = client; alias.send() }"
	c := startProgram(t, map[string]string{"app.ts": src, "client.ts": "export class Client { send() {} }"})
	files := c.Scope.Files
	key := func(at int, name string) semantic.ExpressionKey {
		return semantic.ExpressionKey{Path: "app.ts", Span: semantic.Span{Start: at, End: at + len(name)}}
	}
	use := key(strings.LastIndex(src, "alias"), "alias")
	decl := key(strings.Index(src, "alias"), "alias")
	decl.Role = semantic.DeclarationType
	steps := 0
	var target semantic.Ref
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
			if !ok || steps == 0 || !slices.Equal(v.Inputs, []semantic.ExpressionKey{decl}) || len(v.Types) != 1 {
				t.Fatalf("receiver before binding: %+v steps=%d bindings=%d", v, steps, len(c.Bindings))
			}
			if typ := v.Types[0].Symbol.Anchor; typ.Path != "client.ts" || c.Index.Entities[typ].Name != "Client" {
				t.Fatalf("type: %+v", typ)
			}
		case "references":
			for _, b := range c.Bindings {
				if b.Path == "app.ts" && files[b.Path].References[b.Reference].Name == "send" && len(b.Targets) == 1 {
					target = b.Targets[0].Ref
				}
			}
			if target.Path != "client.ts" || c.Index.Entities[target].Name != "send" {
				t.Fatalf("bound method: %+v", target)
			}
		case "calls":
			calls := c.Calls["app.ts"]
			if len(calls) != 1 || len(calls[0].Targets) != 1 || calls[0].Targets[0].Target != target {
				t.Fatalf("call: %+v", calls)
			}
		}
	}
	if !slices.ContainsFunc(c.Index.Edges, func(e semantic.Edge) bool {
		return e.Kind == pkg.Calls && e.Target == target && c.Index.Entities[e.Source].Name == "run"
	}) {
		t.Fatal("missing projected call from run to Client.send")
	}
}

// +case=An imported static factory can return a type shadowed by a class in the caller.
// +link=component://docs/compiler.md
func TestFactorySelectionAndSignature(t *testing.T) {
	const src = "import { Factory } from './model'; class Session {} export async function run(){ const item = await Factory.open(); item.save() }"
	const model = "export class Session { save() {} } export class Factory { static async open(): Promise<Session> { throw 0 } }"
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	site := func(name string) semantic.SourceLocation {
		start := strings.LastIndex(src, name)
		return semantic.SourceLocation{Path: "app.ts", Span: semantic.Span{Start: start, End: start + len(name)}}
	}
	var factory, open, session, save semantic.Ref
	for i, d := range c.Scope.Files["model.ts"].Declarations {
		ref := semantic.DeclarationRef("model.ts", i)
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
			b := c.Names[site("Factory")]
			if len(b.Targets) != 1 || b.Targets[0].Ref != factory || len(c.Selections) != 0 || len(c.Signatures) != 0 {
				t.Fatalf("factory binding: %+v", b)
			}
		case "signatures":
			results := c.Signatures[open].Results
			if len(results) != 1 || results[0].Symbol.Anchor != session || !slices.Equal(results[0].Layers, []semantic.TypeLayer{semantic.PromiseLayer}) {
				t.Fatalf("declared return: %+v", results)
			}
		case "inference":
			for token, want := range map[string]semantic.Ref{"open": open, "save": save} {
				sel := c.Selections[site(token)]
				if !sel.Known || len(sel.Members) != 1 || sel.Members[0].Ref != want {
					t.Fatalf("%s: %+v", token, sel)
				}
			}
			if c.Selections[site("save")].Receiver.Symbol.Anchor != session || len(c.Calls) != 0 {
				t.Fatal("receiver must be known before call resolution")
			}
		case "references":
			for token, want := range map[string]semantic.Ref{"open": open, "save": save} {
				b := c.CalleeAt("app.ts", site(token).Span)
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
	site := func(name string) semantic.Span {
		start := strings.Index(src, name)
		return semantic.Span{Start: start, End: start + len(name)}
	}
	var load semantic.Ref
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "names":
			b := c.CalleeAt("app.go", site("Load"))
			if b == nil || len(b.Targets) != 1 || b.Targets[0].Path != "lib.go" {
				t.Fatalf("function: %+v", b)
			}
			load = b.Targets[0].Ref
			binding := c.Names[semantic.SourceLocation{Path: "app.go", Span: site("Load")}]
			if len(binding.Targets) != 1 || binding.Targets[0].Ref != load {
				t.Fatalf("callable: %+v", binding)
			}
		case "signatures":
			out := c.Signatures[load].Results
			if len(out) != 2 || c.Index.Entities[out[1].Symbol.Anchor].Name != "Item" {
				t.Fatalf("slots: %+v", out)
			}
		case "members":
			s := c.Selections[semantic.SourceLocation{Path: "app.go", Span: site("Save")}]
			if !s.Known || len(s.Members) != 1 || c.Index.Entities[s.Members[0].Ref].Name != "Save" {
				t.Fatalf("selector: %+v", s)
			}
		}
	}
}

func startProgram(t *testing.T, sources map[string]string) *compilation {
	t.Helper()
	files := map[string]semantic.Facts{}
	for path, src := range sources {
		f, err := language.Extract(t.Context(), path, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = f
	}
	scope, _ := language.Prepare(semantic.NewBuildScope(files, ""), semantic.AnalysisPlan{})
	return Config{Lookup: language.Lookup, Limits: semantic.Limits{Entities: 100, Relations: 200, Evidence: 300}}.start(scope)
}

// +case=A local alias keeps its own identity while its callable supplies the result signature.
// +link=component://docs/compiler.md
func TestCallableBeforeResultSelection(t *testing.T) {
	const src = "import { fetchItem } from './model'; export function run() { const load = fetchItem; load().save() }"
	const model = "export class Item { save() {} } export function fetchItem(): Item { throw 0 }"
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	site := func(token string) semantic.SourceLocation {
		start := strings.LastIndex(src, token)
		return semantic.SourceLocation{Path: "app.ts", Span: semantic.Span{Start: start, End: start + len(token)}}
	}
	load := site("load")
	var fn semantic.Ref
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "names":
			b := c.Names[load]
			if b.ValueSite.Path != "app.ts" || b.ValueSite.Start != strings.Index(src, "load") || len(c.Callables) != 0 {
				t.Fatalf("local binding: %+v", b)
			}
		case "callables":
			b := c.Callables[load]
			if len(b.Targets) != 1 || b.Basis != "callable_binding" || len(c.Selections) != 0 || len(c.Calls) != 0 {
				t.Fatalf("callable: %+v", b)
			}
			fn = b.Targets[0].Ref
			if fn.Path != "model.ts" || c.Scope.Files[fn.Path].Declarations[fn.Declaration].Name != "fetchItem" {
				t.Fatalf("wrong target: %+v", fn)
			}
		case "inference":
			sel := c.Selections[site("save")]
			if len(sel.Members) != 1 || sel.Receiver.Symbol != c.Signatures[fn].Results[0].Symbol || len(c.Calls) != 0 {
				t.Fatalf("result selector: %+v", sel)
			}
		case "calls":
			for call, expr := range c.CandidateCalls(c.Scope.Files[load.Path]) {
				if expr.NameSpan != load.Span {
					continue
				}
				if call.Callee == nil || len(call.Callee.Targets) != 1 || call.Callee.Targets[0].Path != "app.ts" || len(call.Targets) != 1 || call.Targets[0].Target != fn {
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
// +link=component://docs/analysis.md#函数摘要
func TestFunctionSummary(t *testing.T) {
	const factory = `import { Item } from "./item"
export function load() { return new Item(); return unknown() }
export function unused() { return new Item() }`
	const use = `import { load } from "./factory"; export function use() { load().save() }`
	c := startProgram(t, map[string]string{"factory.ts": factory, "use.ts": use, "item.ts": "export class Item { save() {} }"})
	token := func(src, name string) semantic.Span {
		start := strings.Index(src, name)
		return semantic.Span{Start: start, End: start + len(name)}
	}
	load := token(factory, "load")
	result := semantic.ResultKey("factory.ts", load)
	unused := semantic.ResultKey("factory.ts", token(factory, "unused"))
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "control flow":
			summary := c.Flow["factory.ts"].Functions[load]
			if len(summary.Returns) != 1 || summary.Returns[0] != token(factory, "new Item()") || len(c.Values.Read(result)) != 0 {
				t.Fatalf("summary: %+v", summary)
			}
		case "inference":
			value, ok := c.Values.Lookup(result)
			_, used := c.Values.Lookup(unused)
			if !ok || used || len(value.Inputs) != 1 || value.Inputs[0].Span != token(factory, "new Item()") {
				t.Fatalf("demanded result: %+v, unused evaluated: %t", value, used)
			}
			types := value.Types
			selected := c.Selections[semantic.SourceLocation{Path: "use.ts", Span: token(use, "save")}]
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
	for _, phase := range c.pipeline() {
		steps = append(steps, phase.passes...)
	}
	return steps
}

// +case=Binding establishes both targets before the plan selects role precision.
// +link=component://docs/compiler.md#依赖发现与细化
func TestUseRefinementPasses(t *testing.T) {
	for _, level := range []pkg.AnalysisLevel{pkg.O0, pkg.O1, pkg.O2} {
		c := startProgram(t, map[string]string{"a.go": "package p\nvar local = 0\nfunc get() int {return local + remote}", "b.go": "package p\nvar remote = 1"})
		c.Plan = Plan(level)
		var phases []string
		for _, phase := range c.pipeline() {
			phases = append(phases, phase.name)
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
				var want semantic.Role
				if phase.name == "dependency refinement" && (level == pkg.O2 || b.Target.Path == "b.go") {
					want = semantic.RoleRead
				}
				if b.Roles != want || len(c.Index.Occurrences) != 0 {
					t.Fatal(level, phase.name, u)
				}
			}
		}
		if level == pkg.O0 {
			if !slices.Equal(phases, []string{"declaration analysis"}) {
				t.Fatal(phases)
			}
		} else if !slices.Equal(phases[len(phases)-3:], []string{"dependency discovery", "dependency refinement", "projection"}) {
			t.Fatal(phases)
		}
	}
}

// +case=Only a demanded callback binding consumes its expected type.
// Its method receiver and the enclosing call share one selection.
// +link=component://docs/analysis.md#上下文类型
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
	token := func(name string) semantic.Span {
		start := strings.Index(use, name)
		return semantic.Span{Start: start, End: start + len(name)}
	}
	want := semantic.ExpectedTypeKey("use.ts", token("used"))
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		load, ok := c.Values.Lookup(semantic.DeclarationTypeKey("use.ts", want.Span))
		if !ok || !slices.Equal(load.Inputs, []semantic.ExpressionKey{want}) {
			t.Fatalf("parameter inputs: %+v", load.Inputs)
		}
		expected := c.Values.Read(want)
		selection := c.Selections[semantic.SourceLocation{Path: "use.ts", Span: token("save")}]
		if len(expected) != 1 || expected[0].Symbol.Anchor.Path != "api.ts" || len(selection.Members) != 1 || selection.Receiver.Symbol != expected[0].Symbol {
			t.Fatalf("expected type: %+v, selection: %+v", expected, selection)
		}
		if _, found := c.Values.Lookup(semantic.ExpectedTypeKey("use.ts", token("idle"))); found || len(c.Calls) != 0 {
			t.Fatalf("unused parameter evaluated: %t, classified calls: %d", found, len(c.Calls))
		}
		return
	}
	t.Fatal("inference pass missing")
}

// +case=A direct load and a re-export in another document read the same
// declaration fact. Unused declarations cost no inference steps.
// +link=component://docs/analysis.md#声明类型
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
	span := func(start int, name string) semantic.Span {
		return semantic.Span{Start: start, End: start + len(name)}
	}
	decl := semantic.DeclarationTypeKey("lib.ts", span(strings.Index(lib, "client"), "client"))
	idle := semantic.DeclarationTypeKey("lib.ts", span(strings.Index(lib, "idle"), "idle"))
	uses := []semantic.SourceLocation{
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
				if source := c.Names[at].ValueSite; source.Path != decl.Path || source.Span != decl.Span {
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
			key := semantic.ExpressionKey{Path: at.Path, Span: at.Span}
			use, ok := c.Values.Lookup(key)
			if !ok || !slices.Equal(use.Inputs, []semantic.ExpressionKey{decl}) || len(use.Types) != 1 || !use.Types[0].SameType(value.Types[0]) {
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
