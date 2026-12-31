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

func importGraph(t testing.TB, files ...ir.Facts) *ir.Graph {
	t.Helper()
	input := make(map[string]ir.Facts, len(files))
	for _, f := range files {
		input[f.Path] = f
	}
	g := ir.NewGraph(ir.NewAnalysisScope(input), ir.Limits{})
	if err := g.Index.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := g.Index.PrepareImports(t.Context()); err != nil {
		t.Fatal(err)
	}
	return g
}

// +case=The same export survives unrelated changes. Its value, type-only and
// weaker routes share data without changing one another or the old graph.
// +link=component://docs/resource.md#跨批次复用导入绑定
func TestIncrementalImportTargets(t *testing.T) {
	key := ir.ExportKey{Path: "api.ts", Name: "run"}
	api := ir.ExportRule{Key: key, Declaration: ir.DeclarationRef(key.Path, 0), Space: ir.TypeSpace | ir.ValueSpace}
	spare := ir.ExportRule{Key: ir.ExportKey{Path: key.Path, Name: "unused"}, Declaration: ir.DeclarationRef(key.Path, 2), Space: ir.ValueSpace}
	state := new(ir.ExportSolution)
	f := namedImport("app.ts")
	item := ir.ModuleItems(f)[0]
	link := func(source ir.Facts, rules ...ir.ExportRule) moduleBinder {
		t.Helper()
		g := importGraph(t, source)
		g.Preparation.Incremental.Exports = state
		for _, r := range rules {
			if err := g.AddExport(r, 20); err != nil {
				t.Fatal(err)
			}
		}
		if err := binding.LinkExports(t.Context(), g, 20); err != nil {
			t.Fatal(err)
		}
		g.Index.ResolveModule(source, 0, ir.ModuleMatch{Documents: []string{key.Path}})
		return moduleBinder{ctx: t.Context(), namespaces: &NamespaceIndex{Index: g.Index, policy: importPolicy{confidence: ir.Exact}}, limit: 1}
	}
	bind := func(b moduleBinder, confidence ir.Confidence) ir.BoundImport {
		t.Helper()
		b.namespaces.policy = importPolicy{confidence: confidence}
		source := b.namespaces.Files[f.Path]
		item := b.namespaces.ModuleItems[f.Path][0]
		v, failure, err := b.bindImport(source, item)
		if err != nil {
			t.Fatal(err)
		}
		b.namespaces.RecordImportBinding(item.Ref, v, failure)
		return v
	}
	missing := link(f, spare)
	bind(missing, ir.Constrained)
	if got := missing.namespaces.Nodes[item.Ref].ImportFailure(); got != "export_not_bound" {
		t.Fatal(got)
	}
	first := link(f, api)
	exact := bind(first, ir.Exact)
	weak := bind(first, ir.Constrained)
	next := link(f, api, spare)
	if v := bind(next, ir.Constrained); v.Targets != weak.Targets || v.Targets.Values[0].Confidence != ir.Constrained {
		t.Fatal(v)
	}
	if v := bind(next, ir.Speculative); v.Targets.Values[0].Confidence != ir.Speculative {
		t.Fatal(v)
	}
	if v := bind(next, ir.Exact); v.Targets != exact.Targets || v.Targets.Values[0].Confidence != ir.Exact {
		t.Fatal(v)
	}
	typeOnly := namedImport(f.Path)
	typeOnly.Imports[0].Bindings[0].TypeOnly = true
	typed := link(typeOnly, api, spare)
	bind(typed, ir.Constrained)
	if values, _, err := typed.itemTargets(item.Ref, "", false, valueDeclarations); err != nil || len(values) != 0 {
		t.Fatal(values, err)
	}
	if types, _, err := typed.itemTargets(item.Ref, "", false, typeDeclarations); err != nil || len(types) != 1 {
		t.Fatal(types, err)
	}
	next.limit = 0
	if _, _, err := next.bindImport(f, item); !errors.Is(err, ir.ErrEdgeLimit) {
		t.Fatal("cached targets bypassed lookup limit", err)
	}
	api.Declaration = ir.DeclarationRef(key.Path, 1)
	replaced := bind(link(f, api, spare), ir.Constrained)
	if replaced.Targets.Values[0].Declaration != 1 || weak.Targets.Values[0].Declaration != 0 {
		t.Fatal("stale or mutated import targets")
	}
}

// +case=A second matching module replaces the shared projection with a
// merged result. The original targets remain available if the route narrows.
func TestImportRouteChanges(t *testing.T) {
	f := namedImport("app.ts")
	item := ir.ModuleItems(f)[0]
	x := importGraph(t, f).Index
	x.Exports = ir.ExportTable{}
	for _, path := range []string{"a.ts", "b.ts"} {
		x.Exports[ir.ExportKey{Path: path, Name: "run"}] = &ir.ExportBinding{BindingTargets: ir.BindingTargets{
			Declarations: []ir.BindingTarget{{Ref: ir.DeclarationRef(path, 0), Confidence: ir.Exact}},
		}}
	}
	b := moduleBinder{ctx: t.Context(), namespaces: &NamespaceIndex{Index: x, policy: importPolicy{confidence: ir.Constrained}}, limit: 2}
	bind := func(paths ...string) *ir.BindingTargets {
		t.Helper()
		x.ResolveModule(f, 0, ir.ModuleMatch{Documents: paths})
		got, _, err := b.bindImport(f, item)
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
	x := importGraph(t, f).Index
	x.ResolveModule(f, 0, ir.ModuleMatch{Documents: []string{key.Path}})
	x.Exports = ir.ExportTable{key: {Boundary: ir.ExportExternal, External: []ir.ExternalSymbol{origin}}}
	b := moduleBinder{ctx: t.Context(), namespaces: &NamespaceIndex{Index: x, policy: importPolicy{confidence: ir.Constrained}}, limit: 1}
	for _, visible := range []bool{false, true, true, false} {
		e := new(externalUses)
		if visible {
			e.environment.Modules = map[string]map[string]pkg.DeclarationBinding{"sdk": {"run": {Value: "fn"}}}
		}
		x.Resolution.External = map[string]ir.ExternalUses{f.Path: e}
		got, failure, err := b.bindImport(f, item)
		if err != nil {
			t.Fatal(err)
		}
		x.RecordImportBinding(item.Ref, got, failure)
		reason := x.Nodes[item.Ref].ImportFailure()
		if visible {
			if reason != "" || e.forwarded[item.Site] != origin {
				t.Fatal("lost external contract", reason)
			}
		} else if reason != "external_reexport" {
			t.Fatal("missing external boundary", reason)
		}
	}
}

// Eight growing batches share 64 exports. Reset derived views between requests.
func BenchmarkImportBindings(b *testing.B) {
	for _, level := range []ir.Confidence{ir.Exact, ir.Constrained} {
		b.Run(string(level), func(b *testing.B) {
			const batchSize = 64
			const waves = 8
			files := make([]ir.Facts, batchSize*waves)
			for n := range files {
				files[n] = namedImport(fmt.Sprintf("use%d.ts", n))
			}
			ns := &NamespaceIndex{Index: importGraph(b, files...).Index, policy: importPolicy{confidence: level}}
			ns.Exports = make(ir.ExportTable)
			var items []ir.ModuleItem
			for n, file := range files {
				source := fmt.Sprintf("api%d.ts", n%batchSize)
				ns.ResolveModule(file, 0, ir.ModuleMatch{Documents: []string{source}})
				key := ir.ExportKey{Path: source, Name: "run"}
				target := ir.BindingTarget{Ref: ir.DeclarationRef(source, 0), Confidence: ir.Exact}
				ns.Exports[key] = &ir.ExportBinding{BindingTargets: ir.BindingTargets{
					Declarations: []ir.BindingTarget{target}, Values: []ir.BindingTarget{target},
					QueriedValues: []ir.BindingTarget{target}, Items: []ir.BindingTarget{{Ref: ir.ExportItemRef(source, 0), Confidence: ir.Exact}},
				}}
				items = append(items, ns.ModuleItems[file.Path][0])
			}
			binder := moduleBinder{ctx: b.Context(), namespaces: ns, limit: len(files)}
			b.ReportAllocs()
			for b.Loop() {
				for _, existing := range ns.Exports {
					*existing = ir.ExportBinding{BindingTargets: existing.BindingTargets}
				}
				for i := 1; i <= waves; i++ {
					for n, f := range files[:i*batchSize] {
						bound, failure, err := binder.bindImport(f, items[n])
						if err != nil {
							b.Fatal(err)
						}
						ns.RecordImportBinding(items[n].Ref, bound, failure)
					}
				}
			}
		})
	}
}
