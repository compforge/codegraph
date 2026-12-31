package engine

import (
	"bytes"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/codegraph/pkg/graph"
)

// +case=One import statement shares its module decision. Adding the module
// advances only its available names. Restoring either artifact preserves the
// individual rules and the last completed level.
// +link=component://docs/ir/README.md#导入完整性
func TestImportLevels(t *testing.T) {
	main := Document{Path: "app.ts", Content: []byte("import { foo, bar } from './lib'")}
	lib := Document{Path: "lib.ts", Content: []byte("export function foo() {}")}
	for _, tc := range []struct {
		name   string
		level  analysis.Level
		docs   []Document
		status ir.ModuleStatus
		foo    graph.Level
	}{
		{"structure", analysis.O0, []Document{main, lib}, ir.ModuleUnknown, graph.O0},
		{"missing", analysis.O1, []Document{main}, ir.ModuleMissing, graph.O0},
		{"linked", analysis.O1, []Document{main, lib}, ir.ModuleResolved, graph.O1},
		{"full", analysis.O2, []Document{main, lib}, ir.ModuleResolved, graph.O2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			opts := Options{Level: tc.level}
			got, err := Compile(ctx, "imports", tc.docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			check := func(source string, s *SemanticIR) {
				t.Helper()
				for i, want := range []graph.Level{tc.foo, graph.O0} {
					n := s.view.Node(ir.ImportItemRef(main.Path, 0, i))
					if n.NodeKind != pkg.Import || n.Binding == nil || n.Binding.ModuleStatus() != tc.status || n.Level != want {
						t.Fatalf("%s item %d: node=%+v binding=%+v", source, i, n, n.Binding)
					}
					gaps := slices.Collect(n.Gaps(graph.GapContext{Through: tc.level}))
					if tc.status == ir.ModuleResolved && (i == 0 && len(gaps) != 0 || i == 1 && (len(gaps) != 1 || gaps[0].Kind != ir.MissingBinding)) {
						t.Fatalf("%s item %d: %v", source, i, gaps)
					}
				}
				var modules, names, votes int
				for finding := range s.view.Findings() {
					if finding.Module == ir.ModuleMissing {
						modules++
					}
					if finding.Code == "unresolved_import_binding" {
						names++
					}
				}
				for range s.view.MissingModules() {
					votes++
				}
				wantModules, wantNames := 0, 0
				switch tc.status {
				case ir.ModuleMissing:
					wantModules, wantNames = 1, 2
				case ir.ModuleResolved:
					wantNames = 1
				}
				if modules != wantModules || votes != wantModules || names != wantNames {
					t.Fatalf("%s: module findings=%d name failures=%d votes=%d", source, modules, names, votes)
				}
				linked := false
				for e := range s.view.SourceEdges() {
					if e.Kind == pkg.Imports {
						linked = true
						if e.Level != tc.level {
							t.Fatalf("%s edge %+v", source, e)
						}
					}
				}
				if linked != (tc.status == ir.ModuleResolved) {
					t.Fatalf("%s imports=%t", source, linked)
				}
			}
			check("compiled", got)
			var buf bytes.Buffer
			if err := got.Encode(ctx, &buf); err != nil {
				t.Fatal(err)
			}
			decoded, err := DecodeSemanticIR(ctx, &buf)
			if err != nil {
				t.Fatal(err)
			}
			check("decoded", decoded)
			if tc.level != analysis.O0 {
				resumed, err := ResumeSemanticIR(ctx, bytes.NewReader(writeCheckpoint(t, "imports", tc.docs, opts)))
				if err != nil {
					t.Fatal(err)
				}
				check("resumed", resumed)
			}
		})
	}
}

// +case=The import qualifies the member lookup across both restore boundaries.
// Only the qualifier token itself can navigate to the namespace import.
// +link=component://docs/ir/README.md#共享分析进展
func TestCallQualifierEvidence(t *testing.T) {
	ctx := t.Context()
	docs := []Document{{Path: "main.ts", Content: []byte(`
import * as store from "./store"
import {client} from "./client"
export function run() {
    store.save()
    client.send()
    store["read"]()
}`)}}
	opts := Options{Level: analysis.O2}
	check := func(t *testing.T, s *SemanticIR) {
		t.Helper()
		want := ir.ImportItemRef("main.ts", 0, 0)
		var calls int
		for u := range s.view.Uses("main.ts") {
			if u.Form != pkg.Calls {
				continue
			}
			calls++
			name, _, _ := s.view.Syntax("main.ts", u.UseSite)
			if name != "save" {
				if u.Qualifier != nil {
					t.Fatalf("%s qualified by %+v", name, *u.Qualifier)
				}
				continue
			}
			if u.Qualifier == nil || *u.Qualifier != want || u.Direct != nil || len(u.Bindings) != 0 {
				t.Fatalf("unexpected call evidence %+v", u)
			}
			*u.Qualifier = ir.Ref{} // A borrowed view must not expose mutable evidence.
		}
		if calls != 3 {
			t.Fatalf("got %d calls", calls)
		}
		g, err := s.Publish(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		refs := sourceReferences(g, pkg.Calls, "save")
		if len(refs) != 1 || len(g.RelationsFrom(refs[0].ID, pkg.BindsTo)) != 0 {
			t.Fatalf("unexpected member navigation %+v", refs)
		}
	}
	s, err := Compile(ctx, "calls", docs, opts)
	if err != nil {
		t.Fatal(err)
	}
	check(t, s)
	var buf bytes.Buffer
	if err := s.Encode(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeSemanticIR(ctx, &buf)
	if err != nil {
		t.Fatal(err)
	}
	check(t, decoded)
	resumed, err := ResumeSemanticIR(ctx, bytes.NewReader(writeCheckpoint(t, "calls", docs, opts)))
	if err != nil {
		t.Fatal(err)
	}
	check(t, resumed)
}

// +case=Local export aliases stop at the imported name or the implementation.
// The overload signatures are declarations but not separate function values.
// +link=component://docs/ir/README.md#导出完整性
func TestLocalExportTargets(t *testing.T) {
	docs := []Document{
		{Path: "lib.ts", Content: []byte("function parse(x:string): string; function parse(x:number): number; function parse(x:any) {return x}; export {parse as read}")},
		{Path: "api.ts", Content: []byte("import {read} from './lib'; export {read as load, absent}")},
	}
	got, err := Compile(t.Context(), "exports", docs, Options{Level: analysis.O2})
	if err != nil {
		t.Fatal(err)
	}
	for source, want := range map[ir.Ref][]ir.Ref{
		ir.ExportItemRef("lib.ts", 0): {ir.DeclarationRef("lib.ts", 2)},
		ir.ExportItemRef("api.ts", 0): {ir.ImportItemRef("api.ts", 0, 0)},
		ir.ExportItemRef("api.ts", 1): nil,
	} {
		var targets []ir.Ref
		for e := range got.view.Outgoing(source) {
			if e.Kind == pkg.Aliases {
				targets = append(targets, e.Target)
			}
		}
		if !slices.Equal(targets, want) {
			t.Errorf("export %v aliases %v, want %v", source, targets, want)
		}
	}
}

// +case=Binding to an import completes the local hop even when the imported
// module is missing. Neither an unknown name nor an expression can vote for
// another document. Restoration only needs the decision and the aliases.
// +link=component://docs/ir/README.md#导出完整性
func TestExportLevels(t *testing.T) {
	ctx := t.Context()
	const path = "api.ts"
	docs := []Document{{Path: path, Content: []byte(`import {read} from "./lib"
export {read as load, absent}
export default make()
export {save} from "./lib"
export * from "./lib"
export * as tools from "./lib"`)}}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			opts := Options{Level: level}
			got, err := Compile(ctx, "exports", docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			check := func(stage string, s *SemanticIR) {
				t.Helper()
				for _, tc := range []struct {
					ref ir.Ref
					gap graph.GapKind
				}{
					{ir.ExportItemRef(path, 0), ""},
					{ir.ExportItemRef(path, 1), ir.MissingBinding},
					{ir.ExportItemRef(path, 2), ir.MissingTarget},
					{ir.ImportItemRef(path, 0, 0), ir.MissingModule},
					{ir.ImportItemRef(path, 1, 0), ir.MissingModule},
					{ir.ImportItemRef(path, 2, 0), ir.MissingModule},
					{ir.ImportItemRef(path, 3, 0), ir.MissingModule},
				} {
					n := s.view.Node(tc.ref)
					if n.Binding == nil || n.LocalExportTargets() != nil {
						t.Fatalf("%s: invalid published binding %+v", stage, n)
					}
					want := tc.gap
					if level == analysis.O0 {
						want = ir.UncheckedModule
						if n.Binding.IsLocalExport() {
							want = ir.UncheckedTarget
						}
					}
					var gaps []graph.Gap
					wantLevel := level
					if want != "" {
						gaps = []graph.Gap{{Kind: want, Required: graph.O1}}
						wantLevel = graph.O0
					}
					actual := slices.Collect(n.Gaps(graph.GapContext{Through: graph.O2}))
					if n.Level != wantLevel || !slices.Equal(actual, gaps) {
						t.Errorf("%s %s: got %s %v, want %s %v", stage, n.Name, n.Level, actual, wantLevel, gaps)
					}
				}
				count := 0
				for range s.view.MissingModules() {
					count++
				}
				if level == analysis.O0 && count != 0 || level != analysis.O0 && count != 4 {
					t.Fatalf("%s: got %d missing modules", stage, count)
				}
			}
			check("compiled", got)
			restored, err := DecodeSemanticIR(ctx, bytes.NewReader(encodeIR(t, got)))
			if err != nil {
				t.Fatal(err)
			}
			check("decoded", restored)
			if level != analysis.O0 {
				resumed, err := ResumeSemanticIR(ctx, bytes.NewReader(writeCheckpoint(t, "exports", docs, opts)))
				if err != nil {
					t.Fatal(err)
				}
				check("resumed", resumed)
			}
		})
	}
}
