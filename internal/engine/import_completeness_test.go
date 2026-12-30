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
				for gap := range s.view.Gaps() {
					if gap.Module == ir.ModuleMissing {
						modules++
					}
					if gap.Code == "unresolved_import_binding" {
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
				for e := range s.view.Edges() {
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
