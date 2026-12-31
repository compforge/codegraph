package module

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=The same token supplies navigation and the callee, but a read before
// initialization cannot inherit the declaration's value, even via call fallback.
// +link=component://docs/compiler/analysis.md#从导入项到使用位置
func TestReferenceOperand(t *testing.T) {
	decl := ir.Span{Start: 20, End: 23}
	early, late := ir.Span{Start: 5, End: 8}, ir.Span{Start: 31, End: 34}
	f := ir.Facts{
		Path: "app.ts", Lexical: ir.NewScopeFacts(50).BeginAnalysis(),
		Declarations: []ir.Declaration{{Name: "run", Kind: "constant", Parent: -1, NameSpan: decl, ImmutableBinding: true}},
		Values:       &ir.ValueFlow{Values: map[ir.Span]ir.ValueExpr{}},
	}
	f.Lexical.Add(ir.Binding{Name: "run", Target: 0, NameSite: decl, Space: ir.ValueSpace, InitializedAtDeclaration: true})
	for _, site := range []ir.Span{early, late} {
		f.References = append(f.References, ir.Reference{Span: site, Name: "run", Kind: ir.CallTargetUse, Owner: -1})
		f.Values.Values[site] = ir.ValueExpr{Op: ir.ValueName, Name: "run"}
		f.Calls = append(f.Calls, ir.Call{Span: site, NameSpan: site, Name: "run", CalleeReference: len(f.References)})
	}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{TypeSteps: 2})
	if err := (Rules{}).Names(t.Context(), g, g.Scope.Names, 3); err != nil {
		t.Fatal(err)
	}
	for i, site := range []ir.Span{early, late} {
		ref := g.CalleeBinding(f.Path, f.Calls[i])
		if ref == nil || len(ref.Targets) != 1 || ref.Targets[0].Ref != ir.DeclarationRef(f.Path, 0) {
			t.Fatalf("navigation at %v = %+v", site, ref)
		}
		value, ok := g.Resolution.Names[ir.SourceLocation{Path: f.Path, Span: site}]
		if !ok {
			t.Fatalf("missing operand at %v", site)
		}
		if site == early {
			if len(value.Targets) != 0 || value.ValueSite != (ir.SourceLocation{}) {
				t.Fatalf("early read = %+v", value)
			}
		} else if len(value.Targets) != 1 || &value.Targets[0] != &ref.Targets[0] || value.ValueSite != (ir.SourceLocation{Path: f.Path, Span: decl}) {
			t.Fatalf("callee and operand do not share a declaration: %+v, %+v", ref, value)
		}
	}
	if g.Values.Steps != 2 || g.ProofCount() != 3 {
		t.Fatalf("steps = %d, proofs = %d", g.Values.Steps, g.ProofCount())
	}
}

func TestShadowedCallWithoutReference(t *testing.T) {
	f := ir.Facts{Path: "app.ts", Lexical: ir.NewScopeFacts(50).BeginAnalysis()}
	f.Lexical.Add(ir.Binding{Name: "run", Kind: "parameter", Target: -1})
	site := ir.Span{Start: 20, End: 23}
	call := ir.Call{Name: "run", NameSpan: site}
	if !shadowedCallee(f, call, nil) {
		t.Fatal("a private parameter must block fallback to a top-level function")
	}
}

func TestImportOperandVisibility(t *testing.T) {
	first, last := ir.Span{Start: 4, End: 7}, ir.Span{Start: 14, End: 17}
	site := ir.Span{Start: 24, End: 27}
	for _, tc := range []struct {
		name                       string
		unbound, typeQuery, scalar bool
		wantReference, wantValue   int
	}{
		{name: "latest write", wantReference: 1, wantValue: 1},
		{name: "possibly unbound", unbound: true},
		{name: "type-only query", typeQuery: true, wantReference: 1},
		{name: "undemanded scalar", scalar: true, wantReference: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ir.Facts{
				Path: "app", Lexical: ir.NewScopeFacts(50).BeginAnalysis(),
				References: []ir.Reference{{Span: site, Name: "run", Owner: -1, TypeQuery: tc.typeQuery}},
				Values:     &ir.ValueFlow{Values: map[ir.Span]ir.ValueExpr{site: {Op: ir.ValueName, Name: "run", LocalScalar: tc.scalar}}},
			}
			lib := ir.Facts{Path: "lib", Declarations: []ir.Declaration{{Name: "first", Kind: "function", Parent: -1}, {Name: "last", Kind: "function", Parent: -1}}}
			imp := ir.Import{Path: lib.Path}
			for i, span := range []ir.Span{first, last} {
				item := ir.ImportSite{Binding: i}
				f.Lexical.Add(ir.Binding{Name: "run", Kind: "import", Target: -1, Item: item, NameSite: span})
				imp.Bindings = append(imp.Bindings, ir.ImportBinding{Name: lib.Declarations[i].Name, Local: "run", Span: span, TypeOnly: tc.typeQuery})
			}
			f.Imports = []ir.Import{imp}
			g := importGraph(t, f, lib)
			g.Plan.DemandDriven = true
			for i, item := range g.Index.ModuleItems[f.Path] {
				targets := []ir.BindingTarget{{Ref: ir.DeclarationRef(lib.Path, i), Confidence: ir.Exact}}
				g.Index.RecordImportBinding(item.Ref, ir.BoundImport{Targets: &ir.BindingTargets{Values: targets, QueriedValues: targets}}, "")
			}
			g.Index.Reaching = map[string]ir.ReachingDefinitions{f.Path: {Uses: map[ir.Span]ir.DefinitionSet{site: {Sites: []ir.Span{last}, MayBeUnbound: tc.unbound}}}}
			if err := (Rules{}).Names(t.Context(), g, g.Scope.Names, 4); err != nil {
				t.Fatal(err)
			}
			value, ok := g.Resolution.Names[ir.SourceLocation{Path: f.Path, Span: site}]
			if len(g.Bindings) != 1 || len(g.Bindings[0].Targets) != tc.wantReference || ok == tc.scalar || len(value.Targets) != tc.wantValue {
				t.Fatalf("references = %+v, operands = %+v", g.Bindings, g.Resolution.Names)
			}
			for _, targets := range [][]ir.BindingTarget{g.Bindings[0].Targets, value.Targets} {
				if len(targets) > 0 && targets[0].Ref != ir.DeclarationRef(lib.Path, 1) {
					t.Fatalf("wrong import = %+v", targets)
				}
			}
		})
	}
}
