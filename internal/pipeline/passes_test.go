package pipeline

import (
	"slices"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/internal/language"
	"github.com/compforge/codegraph/pkg"
)

// +case=An interface argument adds a possible target only after calls bind. Projection preserves both proofs.
// +link=component://docs/build.md
func TestSemanticGraphPasses(t *testing.T) {
	ctx := t.Context()
	files := map[string]analysis.Facts{}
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
	scope, _ := language.Prepare(analysis.NewBuildScope(files, ""))
	c := Analyzer{Lookup: language.Lookup, Limits: analysis.Limits{Entities: 100, Relations: 200, Evidence: 300}}.compile(scope)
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
				if b.Operation == analysis.TypeConversion {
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
			if len(got) != 2 || got[1].Target.Path != "client.go" || got[1].Confidence != analysis.Speculative || got[1].Location == nil || *got[1].Location != c.Arguments[0].Site {
				t.Fatalf("dispatch: %v", got)
			}
		case "operations":
			var found bool
			for _, op := range c.Operations["api.go"] {
				if op.Kind == pkg.Calls && len(op.Targets) == 2 {
					found = true
				}
			}
			if !found {
				t.Fatal("operation lost the interface or the implementation")
			}
		case "projection":
			for _, u := range c.Index.Uses["api.go"] {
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
	f := analysis.Facts{Path: "a", References: []analysis.Reference{{Kind: analysis.CallTargetUse}}, Calls: []analysis.Call{{}}}
	graph := analysis.NewSemanticGraph(analysis.NewBuildScope(map[string]analysis.Facts{"a": f}, ""), analysis.Limits{})
	target := analysis.DocumentRef("b")
	if err := graph.Bind(f, 0, analysis.ReferenceBinding{Targets: []analysis.BindingTarget{{Ref: target}}}, 1); err != nil {
		t.Fatal(err)
	}
	if err := graph.Classify(t.Context()); err != nil {
		t.Fatal(err)
	}
	site := &graph.Calls["a"][0]
	if err := graph.BindCall(site, 1, analysis.TargetProof{Target: target}); err != analysis.ErrEvidenceLimit || len(site.Targets) != 0 {
		t.Fatal(site, err)
	}
}

// +case=A candidate call does not explain a missing name binding. Suppress only duplicate diagnostics.
func TestCallAndReferenceGaps(t *testing.T) {
	token := analysis.Span{Start: 2, End: 5}
	f := analysis.Facts{Path: "a", References: []analysis.Reference{{Name: "run", Kind: analysis.CallTargetUse, Span: token, Owner: -1}}, Calls: []analysis.Call{{Name: "run", NameSpan: token, Span: analysis.Span{Start: 0, End: 7}}}}
	for _, candidate := range []bool{true, false} {
		g := analysis.NewSemanticGraph(analysis.NewBuildScope(map[string]analysis.Facts{"a": f}, ""), analysis.Limits{})
		if err := g.Bind(f, 0, analysis.ReferenceBinding{Reason: "member_not_bound"}, 2); err != nil {
			t.Fatal(err)
		}
		if err := g.Classify(t.Context()); err != nil {
			t.Fatal(err)
		}
		site := &g.Calls["a"][0]
		want := "dynamic_call"
		if candidate {
			if err := g.BindCall(site, 2, analysis.TargetProof{Target: analysis.DocumentRef("b"), Confidence: analysis.Speculative}); err != nil {
				t.Fatal(err)
			}
			want = "unresolved_reference"
		} else {
			site.Gap = want
		}
		if err := g.RecordOperations(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(g.Gaps) != 1 || g.Gaps[0].Code != want {
			t.Fatalf("candidate=%v got %v", candidate, g.Gaps)
		}
	}
}

// +case=An unresolved composite key may still be a value expression. Only a proven field is a write.
func TestCompositeKeyNeedsBinding(t *testing.T) {
	f := analysis.Facts{Path: "a.go", Language: "go", References: []analysis.Reference{{Kind: analysis.CompositeKeyUse, Name: "Key", Owner: -1}}}
	scope := analysis.NewBuildScope(map[string]analysis.Facts{f.Path: f}, "")
	for _, resolved := range []bool{false, true} {
		g := analysis.NewSemanticGraph(scope, analysis.Limits{})
		b := analysis.ReferenceBinding{Operation: pkg.Writes, Basis: "composite_field"}
		want := pkg.Reads
		if resolved {
			b.Targets = []analysis.BindingTarget{{Ref: analysis.DeclarationRef("type.go", 0), Confidence: analysis.Constrained}}
			want = pkg.Writes
		}
		if err := g.Bind(f, 0, b, 1); err != nil {
			t.Fatal(err)
		}
		if err := g.RecordOperations(t.Context()); err != nil {
			t.Fatal(err)
		}
		if ops := g.Operations[f.Path]; len(ops) != 1 || ops[0].Kind != want {
			t.Fatalf("resolved=%v operations=%v", resolved, ops)
		}
	}
}

// +case=The JS importer runs before the TS re-export, yet both see the complete module graph.
// +link=component://docs/build.md
func TestModuleTargetsAcrossLanguages(t *testing.T) {
	files := map[string]analysis.Facts{}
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
	scope, _ := language.Prepare(analysis.NewBuildScope(files, ""))
	c := Analyzer{Lookup: language.Lookup, Limits: analysis.Limits{Entities: 100, Relations: 200, Evidence: 300}}.compile(scope)
	for _, pass := range c.passes() {
		if err := pass.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", pass.name, err)
		}
		switch pass.name {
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
			if len(c.Index.ImportTargets(analysis.DocumentRef("app.js"))) != 0 {
				t.Fatal("module resolution already published an import")
			}
		case "calls":
			sites := c.Calls["app.js"]
			if len(sites) != 1 || len(sites[0].Targets) != 1 || sites[0].Targets[0].Target.Path != "impl.tsx" {
				t.Fatalf("call did not follow re-export: %+v", sites)
			}
		}
	}
}

// +case=Each built-in declares the phases it participates in before any files are bound.
func TestLanguagePassPlans(t *testing.T) {
	shared := []analysis.Phase{analysis.ModuleTargets, analysis.Imports, analysis.Heritage, analysis.References, analysis.Calls}
	typed := slices.Insert(slices.Clone(shared), 3, analysis.Contracts)
	for lang, want := range map[string][]analysis.Phase{
		"go":     {analysis.Imports, analysis.Receivers, analysis.Heritage, analysis.Contracts, analysis.References, analysis.Calls, analysis.Arguments, analysis.Dispatch},
		"python": shared, "javascript": shared, "typescript": typed, "tsx": typed,
		"gomod": nil,
	} {
		adapter := language.Lookup(lang)
		var got []analysis.Phase
		for _, pass := range (&compilation{SemanticGraph: &analysis.SemanticGraph{}}).passes() {
			phase := analysis.Phase(pass.name)
			if adapter.Passes[phase] != nil {
				got = append(got, phase)
			}
		}
		if !slices.Equal(got, want) || len(got) != len(adapter.Passes) {
			t.Errorf("%s registered %d, ran in order %v, want %v", lang, len(adapter.Passes), got, want)
		}
	}
}
