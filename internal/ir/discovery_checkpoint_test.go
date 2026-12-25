package ir

import (
	"bytes"
	"encoding/gob"
	"maps"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Reject incomplete discovery tables before any pass can index the
// wrong syntax table or silently drop a dependency.
// +link=component://docs/ir.md#恢复依赖分析
func TestCheckpointDiscoveryInputs(t *testing.T) {
	const path = "types.ts"
	target := DeclarationRef(path, 0)
	premature := mergedGraph(t).Uses[path]
	for name, damage := range map[string]func(*graphRecord, *fileDiscoveryRecord){
		"valid":        nil,
		"document":     func(_ *graphRecord, d *fileDiscoveryRecord) { d.Path = "other.ts" },
		"missing call": func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls = d.Calls[1:] },
		"duplicate":    func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls[1].Ordinal = 0 },
		"ordinal":      func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls[1].Ordinal = 2 },
		"callee":       func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls[1].Callee = d.Calls[0].Callee },
		"call owner":   func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls[0].Owner = -2 },
		"call origin":  func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls[0].Origin = "bogus" },
		"call gap":     func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls[0].Gap = "unresolved_reference" },
		"target":       func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls[0].Targets[0].Target = Ref{} },
		"role":         func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls[0].Targets[0].Roles = RoleRead },
		"confidence":   func(_ *graphRecord, d *fileDiscoveryRecord) { d.Calls[0].Targets[0].Confidence = "" },
		"proof": func(_ *graphRecord, d *fileDiscoveryRecord) {
			d.Calls[0].Targets[0].Location = &SourceLocation{Path: "other.ts"}
		},
		"call import": func(_ *graphRecord, d *fileDiscoveryRecord) { d.CallImports = map[int]DirectImport{0: {Item: &target}} },
		"reference import": func(_ *graphRecord, d *fileDiscoveryRecord) {
			d.ReferenceImports = map[int]DirectImport{1: {Item: &target}}
		},
		"missing reference": func(_ *graphRecord, d *fileDiscoveryRecord) { d.References = nil },
		"reference owner":   func(_ *graphRecord, d *fileDiscoveryRecord) { d.References[0].Owner = 3 },
		"decorated":         func(_ *graphRecord, d *fileDiscoveryRecord) { d.References[0].Decorated = 3 },
		"origin":            func(_ *graphRecord, d *fileDiscoveryRecord) { d.References[0].Origin = 255 },
		"reference kind":    func(v *graphRecord, _ *fileDiscoveryRecord) { v.Files[0].References[0].Kind = pkg.UsesResource },
		"resource owner": func(v *graphRecord, _ *fileDiscoveryRecord) {
			v.Files[0].ResourceReferences = []ResourceReference{{Owner: 3}}
		},
		"dependency": func(v *graphRecord, _ *fileDiscoveryRecord) { v.Edges[0].Kind = pkg.Decorates },
		"binding state": func(v *graphRecord, _ *fileDiscoveryRecord) {
			v.Bindings = []ReferenceBinding{{Path: path, State: Bound}}
		},
		"missing target": func(_ *graphRecord, d *fileDiscoveryRecord) {
			var site ReferenceInput
			site.SetOrigin(pkg.OriginRepository)
			d.References[0].Origin = site.origin
		},
		"premature diagnostic": func(v *graphRecord, _ *fileDiscoveryRecord) { v.Gaps = []Gap{{Code: "unresolved_call", Path: path}} },
		"premature use":        func(v *graphRecord, _ *fileDiscoveryRecord) { v.Files[0].Uses = premature },
	} {
		t.Run(name, func(t *testing.T) {
			g := mergedGraph(t)
			g.Uses = nil
			graph := graphRecord{
				Files: []fileRecord{g.View().fileRecord(path)},
				Edges: g.Index.Edges, Entities: slices.Collect(maps.Values(g.Index.Entities)),
			}
			f := &graph.Files[0]
			f.Source = []byte("f();g()")
			f.Calls = []syntaxRecord{{Span: Span{0, 3}}, {Span: Span{4, 7}}}
			f.References[0].Kind = pkg.Decorates
			d := fileDiscoveryRecord{
				Path: path, References: []referenceRecord{{Included: true}},
				Calls: []callRecord{
					{Callee: Span{0, 1}, Targets: []UseBinding{{Target: target, Roles: RoleCall, Confidence: Exact}}},
					{Ordinal: 1, Callee: Span{4, 5}, Origin: pkg.OriginExternal},
				},
			}
			if damage != nil {
				damage(&graph, &d)
			}
			var buf bytes.Buffer
			enc := gob.NewEncoder(&buf)
			for _, item := range []any{graph, 1, d} {
				if err := enc.Encode(item); err != nil {
					t.Fatal(err)
				}
			}
			limits := Limits{Entities: 100, Relations: 100, Evidence: 100}
			got, err := DecodeCheckpoint(t.Context(), gob.NewDecoder(&buf), AnalysisPlan{}, limits)
			if (err != nil) != (damage != nil) || (got == nil) != (damage != nil) {
				t.Fatalf("decoded=%t, error=%v", got != nil, err)
			}
		})
	}
}
