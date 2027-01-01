package module

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=An ambiguous local reference may connect the selected function
// to an import used only in a different declaration. Keep all imports.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestImportDemandAmbiguousLocal(t *testing.T) {
	f := namedImport("main.ts")
	f.Lexical = ir.NewScopeFacts(50).BeginAnalysis()
	for i := range 2 {
		f.Declarations = append(f.Declarations, ir.Declaration{Kind: "function", Parent: -1})
		f.Lexical.Add(ir.Binding{Name: "helper", Target: i, NameSite: ir.Span{Start: i, End: i + 1}})
	}
	use := ir.Span{Start: 20, End: 23}
	f.Lexical.AddInlineImport(use, 0, 0)
	f.References = []ir.Reference{
		{Owner: 0, Name: "helper", Span: ir.Span{Start: 10, End: 16}},
		{Owner: 1, Name: "run", Span: use},
	}
	if got, err := ImportDemand(t.Context(), f, 0); err != nil || got != nil {
		t.Fatalf("expected full discovery, got %v, err %v", got, err)
	}
}

// Each function refers to its predecessor. Only the last function uses
// the import. Repeated references increase edge count without adding declarations.
func BenchmarkImportDemand(b *testing.B) {
	for _, tc := range []struct {
		name                  string
		declarations, repeats int
	}{
		{"small", 16, 1},
		{"chain", 1024, 1},
		{"repeated", 1024, 8},
	} {
		b.Run(tc.name, func(b *testing.B) {
			f := namedImport("main.ts")
			f.Lexical = ir.NewScopeFacts(tc.declarations*tc.repeats + 2).BeginAnalysis()
			for i := range tc.declarations {
				f.Declarations = append(f.Declarations, ir.Declaration{Kind: "function", Parent: -1})
				if i == 0 {
					continue
				}
				for range tc.repeats {
					pos := len(f.References)
					at := ir.Span{Start: pos, End: pos + 1}
					f.RecordLocal(at, i-1)
					f.References = append(f.References, ir.Reference{Owner: i, Name: "prev", Span: at})
				}
			}
			pos := len(f.References)
			at := ir.Span{Start: pos, End: pos + 1}
			f.Lexical.AddInlineImport(at, 0, 0)
			f.References = append(f.References, ir.Reference{Owner: tc.declarations - 1, Name: "run", Span: at})
			b.ReportAllocs()
			for b.Loop() {
				got, err := ImportDemand(b.Context(), f, 0)
				if err != nil || len(got) != 1 || !got.Includes(0) {
					b.Fatalf("import demand %v, err %v", got, err)
				}
			}
		})
	}
}

// +case=An ambiguous public name, an unknown route or an opaque source
// must not exclude another branch of the module.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestForwardImportsUncertain(t *testing.T) {
	named := ir.ImportBinding{Form: ir.FormNamed, Name: "save", Local: "write", ReExport: true}
	for _, other := range []ir.ImportBinding{
		named,
		{Form: ir.FormWildcard, ReExport: true},
		{Form: ir.FormNamed, Name: "Save", Local: "write", ReExport: true, TypeOnly: true},
	} {
		f := ir.Facts{Lexical: ir.NewScopeFacts(10).BeginAnalysis(), Imports: []ir.Import{
			{Bindings: []ir.ImportBinding{named}},
			{Bindings: []ir.ImportBinding{other}},
		}}
		demand, err := ForwardImports(t.Context(), f, map[string]bool{"write": true})
		if err != nil || demand != nil {
			t.Fatalf("other=%+v demand=%v err=%v", other, demand, err)
		}
	}
}
