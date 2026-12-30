package module

import (
	"errors"
	"fmt"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

type importPolicy struct {
	Policy
	confidence ir.Confidence
}

func (p importPolicy) ImportConfidence(ir.Import, int) ir.Confidence { return p.confidence }

func namedImport(path string) ir.Facts {
	return ir.Facts{Path: path, Imports: []ir.Import{{Path: "./api", Bindings: []ir.ImportBinding{{Form: ir.FormNamed, Name: "run"}}}}}
}

// +case=The same export survives unrelated changes. Its value, type-only and
// weaker routes share data without changing one another or the old graph.
// +link=component://docs/resource.md#跨批次复用导入绑定
func TestIncrementalImportTargets(t *testing.T) {
	key := ir.ExportKey{Path: "api.ts", Name: "run"}
	api := ir.ExportRule{Key: key, Declaration: ir.DeclarationRef(key.Path, 0), Space: ir.TypeSpace | ir.ValueSpace}
	spare := ir.ExportRule{Key: ir.ExportKey{Path: "other.ts", Name: "unused"}, Declaration: ir.DeclarationRef("other.ts", 0), Space: ir.ValueSpace}
	state := new(ir.ExportSolution)
	f := namedImport("app.ts")
	item := ir.ModuleItems(f)[0]
	link := func(rules ...ir.ExportRule) moduleBinder {
		t.Helper()
		g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
		g.Preparation.Incremental.Exports = state
		for _, r := range rules {
			if err := g.AddExport(r, 20); err != nil {
				t.Fatal(err)
			}
		}
		if err := binding.LinkExports(t.Context(), g, 20); err != nil {
			t.Fatal(err)
		}
		g.Index.Modules = map[ir.ImportKey]ir.ModuleMatch{f.Imports[0].Key(f.Path): {Documents: []string{key.Path}}}
		return moduleBinder{ctx: t.Context(), namespaces: &NamespaceIndex{Index: g.Index, policy: importPolicy{confidence: ir.Exact}}, limit: 1}
	}
	bind := func(b moduleBinder, confidence ir.Confidence) ir.BoundImport {
		t.Helper()
		b.namespaces.policy = importPolicy{confidence: confidence}
		v, err := b.bindImport(f, item)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := bind(link(spare), ir.Constrained); v.Failure != "export_not_bound" {
		t.Fatal(v)
	}
	first := link(api)
	exact := bind(first, ir.Exact)
	weak := bind(first, ir.Constrained)
	next := link(api, spare)
	if v := bind(next, ir.Constrained); v.Targets != weak.Targets || v.Targets.Values[0].Confidence != ir.Constrained {
		t.Fatal(v)
	}
	if v := bind(next, ir.Speculative); v.Targets.Values[0].Confidence != ir.Speculative {
		t.Fatal(v)
	}
	if v := bind(next, ir.Exact); v.Targets != exact.Targets || v.Targets.Values[0].Confidence != ir.Exact {
		t.Fatal(v)
	}
	item.Binding.TypeOnly = true
	typed := bind(next, ir.Constrained)
	next.namespaces.BoundImports = map[ir.Ref]ir.BoundImport{item.Ref: typed}
	if values, _, err := next.itemTargets(item.Ref, "", false, valueDeclarations); err != nil || len(values) != 0 {
		t.Fatal(values, err)
	}
	if types, _, err := next.itemTargets(item.Ref, "", false, typeDeclarations); err != nil || len(types) != 1 {
		t.Fatal(types, err)
	}
	item.Binding.TypeOnly = false
	next.limit = 0
	if _, err := next.bindImport(f, item); !errors.Is(err, ir.ErrEdgeLimit) {
		t.Fatal("cached targets bypassed lookup limit", err)
	}
	api.Declaration = ir.DeclarationRef(key.Path, 1)
	replaced := bind(link(api, spare), ir.Constrained)
	if replaced.Targets.Values[0].Declaration != 1 || weak.Targets.Values[0].Declaration != 0 {
		t.Fatal("stale or mutated import targets")
	}
}

// +case=A second matching module replaces the shared projection with a
// merged result. The original targets remain available if the route narrows.
func TestImportRouteChanges(t *testing.T) {
	f := namedImport("app.ts")
	item := ir.ModuleItems(f)[0]
	key := f.Imports[0].Key(f.Path)
	x := ir.NewIndex(nil)
	x.Modules = make(map[ir.ImportKey]ir.ModuleMatch)
	x.Exports = ir.ExportTable{}
	for _, path := range []string{"a.ts", "b.ts"} {
		x.Exports[ir.ExportKey{Path: path, Name: "run"}] = &ir.ExportBinding{BindingTargets: ir.BindingTargets{
			Declarations: []ir.BindingTarget{{Ref: ir.DeclarationRef(path, 0), Confidence: ir.Exact}},
		}}
	}
	b := moduleBinder{ctx: t.Context(), namespaces: &NamespaceIndex{Index: x, policy: importPolicy{confidence: ir.Constrained}}, limit: 2}
	bind := func(paths ...string) *ir.BindingTargets {
		t.Helper()
		x.Modules[key] = ir.ModuleMatch{Documents: paths}
		got, err := b.bindImport(f, item)
		if err != nil || got.Targets == nil || len(got.Targets.Declarations) != len(paths) {
			t.Fatalf("paths=%v targets=%v err=%v", paths, got.Targets, err)
		}
		return got.Targets
	}
	first := bind("a.ts")
	both := bind("a.ts", "b.ts")
	if both.Declarations[1].Path != "b.ts" || bind("b.ts").Declarations[0].Path != "b.ts" || bind("a.ts") != first || len(first.Declarations) != 1 {
		t.Fatal("module changes leaked into a shared import")
	}
}

func TestForwardedImportEnvironment(t *testing.T) {
	f := namedImport("app.ts")
	item := ir.ModuleItems(f)[0]
	origin := ir.ExternalSymbol{Module: "sdk", Name: "run"}
	key := ir.ExportKey{Path: "api.ts", Name: "run"}
	x := ir.NewIndex(nil)
	x.Modules = map[ir.ImportKey]ir.ModuleMatch{f.Imports[0].Key(f.Path): {Documents: []string{key.Path}}}
	x.Exports = ir.ExportTable{key: {Boundary: ir.ExportExternal, External: []ir.ExternalSymbol{origin}}}
	b := moduleBinder{ctx: t.Context(), namespaces: &NamespaceIndex{Index: x, policy: importPolicy{confidence: ir.Constrained}}, limit: 1}
	for _, visible := range []bool{false, true, true, false} {
		e := new(externalUses)
		if visible {
			e.environment.Modules = map[string]map[string]pkg.DeclarationBinding{"sdk": {"run": {Value: "fn"}}}
		}
		x.Resolution.External = map[string]ir.ExternalUses{f.Path: e}
		got, err := b.bindImport(f, item)
		if err != nil {
			t.Fatal(err)
		}
		if visible {
			if got.Failure != "" || e.forwarded[item.Site] != origin {
				t.Fatal("lost external contract", got)
			}
		} else if got.Failure != "external_reexport" {
			t.Fatal(got)
		}
	}
}

// Eight growing batches share 64 exports. Reset derived views between requests.
func BenchmarkImportBindings(b *testing.B) {
	for _, level := range []ir.Confidence{ir.Exact, ir.Constrained} {
		b.Run(string(level), func(b *testing.B) {
			const batchSize = 64
			const waves = 8
			ns := &NamespaceIndex{Index: &ir.Index{Modules: make(map[ir.ImportKey]ir.ModuleMatch), Exports: make(ir.ExportTable)}, policy: importPolicy{confidence: level}}
			var files []ir.Facts
			var items []ir.ModuleItem
			for n := range batchSize * waves {
				file := namedImport(fmt.Sprintf("use%d.ts", n))
				source := fmt.Sprintf("api%d.ts", n%batchSize)
				ns.Modules[file.Imports[0].Key(file.Path)] = ir.ModuleMatch{Documents: []string{source}}
				key := ir.ExportKey{Path: source, Name: "run"}
				target := ir.BindingTarget{Ref: ir.DeclarationRef(source, 0), Confidence: ir.Exact}
				ns.Exports[key] = &ir.ExportBinding{BindingTargets: ir.BindingTargets{
					Declarations: []ir.BindingTarget{target}, Values: []ir.BindingTarget{target},
					QueriedValues: []ir.BindingTarget{target}, Items: []ir.BindingTarget{{Ref: ir.ExportItemRef(source, 0), Confidence: ir.Exact}},
				}}
				files = append(files, file)
				items = append(items, ir.ModuleItems(file)[0])
			}
			binder := moduleBinder{ctx: b.Context(), namespaces: ns, limit: len(files)}
			b.ReportAllocs()
			for b.Loop() {
				for _, existing := range ns.Exports {
					*existing = ir.ExportBinding{BindingTargets: existing.BindingTargets}
				}
				for i := 1; i <= waves; i++ {
					ns.BoundImports = make(map[ir.Ref]ir.BoundImport)
					for n, f := range files[:i*batchSize] {
						bound, err := binder.bindImport(f, items[n])
						if err != nil {
							b.Fatal(err)
						}
						ns.BoundImports[items[n].Ref] = bound
					}
				}
			}
		})
	}
}
