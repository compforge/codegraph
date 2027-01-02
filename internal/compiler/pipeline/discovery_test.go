package pipeline

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/analysis/dependency"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/codegraph/pkg/graph"
)

// +case=After preparation the shared passes can discover unbound external sites,
// checked builtins and shadowed names without a language environment.
// +case=The dynamic and unresolved calls both produce findings. Only the latter has a target gap.
// +link=component://docs/ir/README.md#语义完整性
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func TestDiscoveryWithoutLanguageState(t *testing.T) {
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			c := startProgram(t, map[string]string{
				"a.go":         "package p; func run(){ _ = ID(1); _ = len(values); missing.Send() }",
				"b.go":         "package p; type ID int; var values []int",
				"package.json": `{"name":"app"}`,
				"app.ts":       `import {load} from "vendor"; class Item {}; function run(s:string){ load(); s.trim(); return Item }`,
				"app.py":       "def shadow(len):\n    return len()\n",
			})
			c.Plan = Plan(level)
			prepared := false
			for _, step := range c.passes() {
				if err := step.run(t.Context()); err != nil {
					t.Fatal(step.name, err)
				}
				if step.name == "prepare discovery" {
					prepared = true
					want := ir.ImportItemRef("app.ts", 0, 0)
					load := c.Calls["app.ts"][0]
					ref := c.Discovery["app.ts"].References[0]
					if ref.Direct == nil || *ref.Direct != want || load.Direct != ref.Direct {
						t.Fatal("call did not borrow its reference's direct import", load, ref)
					}
					if c.Calls["app.ts"][1].Direct != nil {
						t.Fatal("member call inherited an import")
					}
					if !c.Discovery["a.go"].Rules.TypeOnlyDeclarations || c.Discovery["app.ts"].Rules.TypeOnlyDeclarations {
						t.Fatal("incorrect type and value spaces")
					}
					for path, f := range c.Scope.Files {
						if f.Lexical != nil {
							t.Fatalf("%s: discovery retained lexical inputs", path)
						}
						f.Language = ""
						c.Scope.Files[path] = f
					}

					if c.Scope.Resolution.External != nil {
						t.Fatal("discovery retained external name resolvers")
					}
					c.DirectImports = nil
					c.FinishPreparation()
				}
			}
			if !prepared {
				t.Fatal("missing prepare discovery step")
			}
			find := func(path string, form pkg.RelationKind, ordinal int, want pkg.TargetOrigin) ir.Use {
				t.Helper()
				for _, u := range c.Uses[path] {
					if u.Form != form || u.Ordinal != ordinal {
						continue
					}
					if u.Origin != want || want.OutsideRepository() && (u.Status != pkg.StatusResolved || len(u.Bindings) != 0 || u.FindingID != 0) {
						t.Fatalf("%s: got %+v, want %s", path, u, want)
					}
					return u
				}
				t.Fatalf("%s: missing %s[%d]", path, form, ordinal)
				return ir.Use{}
			}
			// ID(1) is a conversion. The remaining calls keep their original ordinals.
			find("a.go", pkg.Calls, 1, pkg.OriginBuiltin)
			call := find("a.go", pkg.Calls, 2, pkg.OriginUnknown)
			callee := find("a.go", ir.CallTargetUse, 3, pkg.OriginUnknown)
			findings := slices.Collect(c.Findings())
			if call.FindingID == 0 || findings[call.FindingID-1].Reference != "missing.Send" || callee.FindingID != 0 {
				t.Fatal(call, callee, findings)
			}
			shadow := find("app.py", pkg.Calls, 0, pkg.OriginUnknown)
			if shadow.Status != pkg.StatusDynamic || shadow.FindingID == 0 || findings[shadow.FindingID-1].Code != "dynamic_call" {
				t.Fatal(shadow, findings)
			}
			ctx := graph.GapContext{Through: level}
			if gaps := slices.Collect(shadow.Gaps(ctx)); len(gaps) != 0 || shadow.Level != level {
				t.Fatalf("dynamic call at %s: level %s, gaps %v", level, shadow.Level, gaps)
			}
			wantGap := graph.Gap{Kind: ir.MissingTarget, Required: graph.O1}
			if gaps := slices.Collect(call.Gaps(ctx)); len(gaps) != 1 || gaps[0] != wantGap || call.Level != graph.O0 {
				t.Fatalf("unresolved call at %s: level %s, gaps %v", level, call.Level, gaps)
			}
			load := find("app.ts", pkg.Calls, 0, pkg.OriginExternal)
			ref := find("app.ts", ir.CallTargetUse, 0, pkg.OriginExternal)
			if load.Direct == nil || load.Direct != ref.Direct {
				t.Fatal(load, ref)
			}
			find("app.ts", pkg.Calls, 1, pkg.OriginBuiltin)
			find("app.ts", ir.CallTargetUse, 2, pkg.OriginBuiltin)
			item := find("app.ts", ir.NameUse, 3, pkg.OriginRepository)
			var want ir.Role
			if level == analysis.O2 {
				want = ir.RoleRead
			}
			if len(item.Bindings) != 1 || item.Bindings[0].Roles != want || item.Bindings[0].Confidence != ir.Exact {
				t.Fatal(item)
			}
		})
	}
}

// +case=Bindings may arrive out of source order and be refined before
// discovery. Equal spans do not make two reference ordinals interchangeable.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func TestDiscoveryReferenceBindings(t *testing.T) {
	f := ir.Facts{Path: "main.ts", References: []ir.Reference{
		{Name: "read", Owner: -1}, {Name: "skip", Owner: -1}, {Name: "other", Owner: -1},
	}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{})
	g.DiscoveryFor(f.Path).References[1].NonSymbol = true
	// Force growth after the first binding and keep both proofs for read.
	g.Bindings = make([]ir.ReferenceBinding, 0, 1)
	for _, ordinal := range []int{2, 0, 0} {
		if err := g.Bind(f, ordinal, ir.ReferenceBinding{Reason: "member_not_bound"}, 1); err != nil {
			t.Fatal(err)
		}
	}
	g.Bindings[2].Origin = pkg.OriginExternal
	if err := dependency.PrepareDiscovery(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	sites := g.Discovery[f.Path].References
	if g.BindingFor(sites[0]) != &g.Bindings[2] || g.BindingFor(sites[1]) != nil || g.BindingFor(sites[2]) != &g.Bindings[0] {
		t.Fatalf("wrong binding by ordinal: %+v", sites)
	}
	if err := g.VerifyDiscovery(t.Context()); err != nil {
		t.Fatal(err)
	}
	saved := sites[2]
	sites[2] = sites[0]
	if err := g.VerifyDiscovery(t.Context()); err == nil {
		t.Fatal("accepted a binding for another reference")
	}
	sites[2] = saved
	if err := dependency.DiscoverUses(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	uses := g.Uses[f.Path]
	findings := slices.Collect(g.Findings())
	if len(uses) != 2 || uses[0].Origin != pkg.OriginExternal || uses[1].Ordinal != 2 || len(findings) != 1 || findings[0].Reference != "other" {
		t.Fatal(uses, findings)
	}
}

// +case=Partial binding can leave Go names unclassified. Refine only
// implicit roles, using the full target set to decide whether O1 defers.
func TestDiscoveryTypeRoles(t *testing.T) {
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		f := ir.Facts{Path: "a.go", References: []ir.Reference{
			{Name: "X", Owner: -1}, {Name: "X", Owner: -1},
			{Name: "X", Owner: -1, Kind: ir.CompositeKeyUse}, {Name: "X", Owner: -1, Kind: ir.CompositeKeyUse},
		}}
		g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{})
		g.Plan = Plan(level)
		g.DiscoveryFor(f.Path).Rules.TypeOnlyDeclarations = true
		local := ir.BindingTarget{Ref: ir.DeclarationRef(f.Path, 0), Confidence: ir.Constrained}
		remote := ir.BindingTarget{Ref: ir.DeclarationRef("b.go", 0), Confidence: ir.Speculative}
		g.Nodes[local.Ref] = ir.Node{Node: local.Ref.Node(), NodeKind: pkg.Struct}
		g.Nodes[remote.Ref] = ir.Node{Node: remote.Ref.Node(), NodeKind: pkg.Variable}
		for i, b := range []ir.ReferenceBinding{
			{Targets: []ir.BindingTarget{local}},
			{Targets: []ir.BindingTarget{local, remote}, Basis: "lexical_name"},
			{Targets: []ir.BindingTarget{local}},
			{Targets: []ir.BindingTarget{local}, Operation: pkg.Writes},
		} {
			if err := g.Bind(f, i, b, 5); err != nil {
				t.Fatal(err)
			}
		}
		if err := dependency.PrepareDiscovery(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		if err := dependency.DiscoverUses(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		uses := g.Uses[f.Path]
		want := ir.RoleType
		if level == analysis.O1 {
			want = 0
		}
		if len(uses) != 4 || uses[0].Bindings[0].Roles != want || uses[2].Bindings[0].Roles != ir.RoleType || uses[3].Bindings[0].Roles != ir.RoleWrite {
			t.Fatal(level, uses)
		}
		mixed := uses[1].Bindings
		if len(mixed) != 2 || mixed[0].Roles != ir.RoleType || mixed[1].Roles != 0 || mixed[1].Confidence != ir.Speculative || mixed[1].Basis != "lexical_name" {
			t.Fatal(level, mixed)
		}
		if uses[1].Level != analysis.O0 || !g.Plan.NeedsRole(&uses[1]) {
			t.Fatal("one unclassified candidate must keep the role gap open", uses[1])
		}
		if err := dependency.RefineUses(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		if uses[1].Level != level || mixed[0].Roles != ir.RoleType || mixed[1].Roles != ir.RoleRead || uses[3].Bindings[0].Roles != ir.RoleWrite {
			t.Fatal("refinement changed an explicit role or missed a candidate", uses)
		}
	}
}

// +case=Only the callee binding is covered by a call diagnostic. Another
// reference at the same token must retain its own failure.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func TestCallAndReferenceIdentity(t *testing.T) {
	token := ir.Span{Start: 0, End: 3}
	f := ir.Facts{
		Path:  "main.ts",
		Calls: []ir.Call{{Name: "run", CalleeReference: 1, NameSpan: token, Span: ir.Span{Start: 0, End: 5}}},
		References: []ir.Reference{
			{Name: "run", Kind: ir.CallTargetUse, Span: token, Owner: -1},
			{Name: "run", Kind: pkg.UsesType, Span: token, Owner: -1},
		},
	}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{})
	for i, reason := range []string{"callee_missing", "type_missing"} {
		if err := g.Bind(f, i, ir.ReferenceBinding{Reason: reason}, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := dependency.Classify(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	if err := dependency.PrepareDiscovery(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	g.RecordUnbound(&g.Calls[f.Path][0], ir.UnknownCallee)
	if err := dependency.DiscoverUses(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	uses := g.Uses[f.Path]
	findings := slices.Collect(g.Findings())
	if len(uses) != 3 || len(findings) != 2 || uses[0].FindingID != 1 || uses[1].FindingID != 0 || uses[2].FindingID != 2 ||
		findings[0].Reason != "callee_missing" || findings[1].Reason != "type_missing" {
		t.Fatalf("unexpected diagnostic ownership: uses=%+v findings=%+v", uses, findings)
	}
	want := []ir.SiteID{
		{Path: f.Path, Kind: ir.SiteCall, Ordinal: 0},
		{Path: f.Path, Kind: ir.SiteReference, Ordinal: 0},
		{Path: f.Path, Kind: ir.SiteReference, Ordinal: 1},
	}
	for i, u := range uses {
		if got := u.ID(f.Path); got != want[i] {
			t.Fatalf("site %d: got %+v, want %+v", i, got, want[i])
		}
	}
}

// +case=Two call targets can share both span and kind. Only the linked
// reference supplies the binding, even when another one is bound last.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func TestCalleeReferenceIdentity(t *testing.T) {
	token := ir.Span{Start: 1, End: 4}
	ref := ir.Reference{Name: "run", Kind: ir.CallTargetUse, Span: token, Owner: -1}
	f := ir.Facts{Path: "main.ts", References: []ir.Reference{ref, ref}, Calls: []ir.Call{
		{Name: "run", NameSpan: token, CalleeReference: 2},
		{NameSpan: token, CalleeExpression: token},
	}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{})
	g.Bindings = make([]ir.ReferenceBinding, 0, 1)
	for _, ordinal := range []int{1, 1, 0} {
		if err := g.Bind(f, ordinal, ir.ReferenceBinding{}, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := dependency.Classify(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	calls := g.Calls[f.Path]
	if len(calls) != 2 || calls[0].Callee != &g.Bindings[1] || calls[1].Callee != nil {
		t.Fatalf("wrong lexical callees: %+v", calls)
	}
}

// +case=A call can lack a usable name reference. Only then can a separate
// lookup supply its import. A local binding wins over a same-span import hint.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func TestDirectImportWithoutCalleeBinding(t *testing.T) {
	const path = "app.ts"
	at := ir.Span{Start: 10, End: 14}
	item := ir.ImportItemRef(path, 0, 0)
	for _, tc := range []struct {
		name              string
		reference         int
		skip, local, want bool
	}{
		{"no reference", 0, false, false, true},
		{"omitted reference", 1, true, false, true},
		{"local reference", 1, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ir.Facts{Path: path, Calls: []ir.Call{{Name: "save", NameSpan: at, Imported: true, CalleeReference: tc.reference}}}
			if tc.reference != 0 {
				f.References = []ir.Reference{{Name: "save", Span: at, Owner: -1, Kind: ir.CallTargetUse}}
			}
			if tc.local {
				f.Declarations = []ir.Declaration{{Name: "save", Kind: "function", Parent: -1}}
				f.RecordLocal(at, 0)
			}
			g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{path: f}), ir.Limits{})
			g.DirectImports = map[ir.SourceLocation]ir.Ref{{Path: path, Span: at}: item}
			if tc.skip {
				g.DiscoveryFor(path).References[0].NonSymbol = true
			}
			if err := dependency.Classify(t.Context(), g); err != nil {
				t.Fatal(err)
			}
			if err := dependency.PrepareDiscovery(t.Context(), g); err != nil {
				t.Fatal(err)
			}
			direct := g.Calls[path][0].Direct
			if (direct != nil) != tc.want || direct != nil && *direct != item {
				t.Fatalf("unexpected import: %v", direct)
			}
		})
	}
}

// +case=An included receiver owns even a negative lookup. Without one,
// independent evidence at the receiver token can still identify a module.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func TestReceiverQualifier(t *testing.T) {
	const path = "main.ts"
	recv, member := ir.Span{End: 3}, ir.Span{Start: 4, End: 8}
	item := ir.ImportItemRef(path, 0, 0)
	for _, tc := range []struct {
		name              string
		reference         int
		omit, local, want bool
	}{
		{name: "namespace", reference: 1, want: true},
		{name: "no reference", want: true},
		{name: "omitted reference", reference: 1, omit: true, want: true},
		{name: "local receiver", reference: 1, local: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ir.Facts{Path: path, MemberReceivers: map[ir.Span]ir.Span{member: recv},
				Calls: []ir.Call{{Receiver: "api", Name: "save", NameSpan: member, Span: ir.Span{End: 10}, ReceiverReference: tc.reference}}}
			if tc.reference != 0 {
				f.References = []ir.Reference{{Name: "api", Span: recv, Owner: -1, Kind: ir.NameUse}}
			}
			if tc.local {
				f.Declarations = []ir.Declaration{{Name: "api", Kind: "variable", Parent: -1}}
				f.RecordLocal(recv, 0)
			}
			g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{path: f}), ir.Limits{})
			g.Nodes[item] = ir.Node{NodeKind: pkg.Import, Location: &ir.SourceLocation{Path: path}, Binding: &ir.ModuleBinding{Form: ir.FormNamespace}}
			g.DirectImports = map[ir.SourceLocation]ir.Ref{{Path: path, Span: recv}: item}
			if tc.omit {
				g.DiscoveryFor(path).References[0].NonSymbol = true
			}
			if err := dependency.Classify(t.Context(), g); err != nil {
				t.Fatal(err)
			}
			if err := dependency.PrepareDiscovery(t.Context(), g); err != nil {
				t.Fatal(err)
			}
			site := g.Calls[path][0]
			if site.Direct != nil || (site.Qualifier != nil) != tc.want || site.Qualifier != nil && *site.Qualifier != item {
				t.Fatalf("unexpected call evidence: %+v", site)
			}
			if tc.reference != 0 && !tc.omit && site.Qualifier != g.Discovery[path].References[0].Direct {
				t.Fatal("receiver and call made independent import decisions")
			}
		})
	}
}
