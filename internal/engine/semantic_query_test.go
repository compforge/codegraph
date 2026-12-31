package engine

import (
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/inspect"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Adding the missing module rebinds just the imported call. The shadowed
// call stays dynamic and the previous view retains its diagnostic.
// +link=component://docs/backend/README.md#按源码位置查询
func TestSemanticQueryRebinding(t *testing.T) {
	const goSource = `package app
import renamed "example.org/app/lib"
import "example.org/sdk"
func Run() {}
func Entry() { sdk.Ping("π"); renamed.Run() }
func Shadow(renamed struct{ Run func() }) { renamed.Run() }
func Outer() int {
    var saved = 1
    inner := func() int { return saved }
    _ = inner
    return saved
}`
	const python = `from .lib import Run as Work
from sdk import Ping
def Run(): pass
def Entry(): Ping("π"); Work()
def Shadow(Work): Work()
def Outer():
    saved = 1
    def Inner(): return saved
    return saved
`
	const js = `import {Run as Work} from "./lib"
import {Ping} from "sdk"
function Run() {}
export function Entry() { Ping("π"); Work() }
function Shadow(Work) { Work() }
function Outer() {
    const saved = 1
    function Inner() { return saved }
    return saved
}`
	const jsLib = "export function Run() {}"
	extractor := newTestExtractor(t, nil)
	goMod := extractTestFacts(t, extractor, "go.mod", "module example.org/app\n")
	pyProject := extractTestFacts(t, extractor, "pyproject.toml", "[project]\nname='app'\n")
	pkgJSON := extractTestFacts(t, extractor, "package.json", `{"name":"app"}`)
	for _, tc := range []struct {
		ext, source, libPath, lib, call string
		manifest                        Facts
	}{
		{"go", goSource, "lib/lib.go", "package lib; func Run() {}", "renamed.Run()", goMod},
		{"py", python, "pkg/lib.py", "def Run(): pass\n", "Work()", pyProject},
		{"ts", js, "pkg/lib.ts", jsLib, "Work()", pkgJSON},
		{"tsx", js, "pkg/lib.tsx", jsLib, "Work()", pkgJSON},
		{"js", js, "pkg/lib.js", jsLib, "Work()", pkgJSON},
	} {
		path := "pkg/entry." + tc.ext
		entry := extractTestFacts(t, extractor, path, tc.source)
		lib := extractTestFacts(t, extractor, tc.libPath, tc.lib)
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			t.Run(tc.ext+"/"+string(level), func(t *testing.T) {
				one := func(v ir.View, offset int) inspect.Match {
					t.Helper()
					got := inspect.At(v, path, offset)
					if len(got) != 1 {
						t.Fatalf("byte %d: want one use, got %+v", offset, got)
					}
					return got[0]
				}

				// Query the closing parenthesis to exclude overlapping callee reads.
				pos := strings.Index(tc.source, tc.call) + len(tc.call) - 1
				old := compileQueryIR(t, level, tc.manifest, entry)
				missing := one(old, pos)
				if missing.Form != pkg.Calls || missing.Origin != pkg.OriginUnknown || missing.Status != pkg.StatusUnresolved || len(missing.Bindings) != 0 ||
					missing.Finding == nil || missing.Finding.Code != "unresolved_call" || missing.Finding.Span != missing.Span || missing.Finding.Path != path {
					t.Fatalf("missing module: %+v, finding %+v", missing, missing.Finding)
				}

				if tc.ext != "go" && (missing.Direct == nil || *missing.Direct != ir.ImportItemRef(path, 0, 0)) {
					t.Fatalf("missing module lost its import alias: %+v", missing)
				}
				current := compileQueryIR(t, level, tc.manifest, entry, lib)
				call := one(current, pos)
				if call.Form != pkg.Calls || current.Node(call.Owner).Name != "Entry" || current.File(path).Text(call.Span) != tc.call ||
					call.Status != pkg.StatusResolved || call.Origin != pkg.OriginRepository || call.Finding != nil || len(call.Bindings) != 1 {
					t.Fatalf("rebound call: %+v", call)
				}
				basis := "imported_binding"
				if tc.ext == "go" {
					basis = "imported_function"
					if call.Receiver != "renamed" || call.Name != "Run" || call.Direct != nil {
						t.Fatalf("qualified call: %+v", call)
					}
				} else if call.Name != "Work" || call.Direct == nil || *call.Direct != ir.ImportItemRef(path, 0, 0) ||
					missing.Finding.Reason != "import_target_unknown" || missing.Finding.ImportFailure != "module_not_loaded" {
					t.Fatalf("named import: %+v, prior finding %+v", call, missing.Finding)
				}
				want := ir.UseBinding{Target: ir.DeclarationRef(tc.libPath, 0), Roles: ir.RoleCall, Evidence: ir.Evidence{Confidence: pkg.Exact, Basis: basis}}
				if call.Bindings[0] != want || call.ID(path) != missing.ID(path) || call.UseSite != missing.UseSite {
					t.Fatalf("rebind: old %+v, new %+v, want proof %+v", missing, call, want)
				}

				if again := one(old, pos); !reflect.DeepEqual(again, missing) {
					t.Fatalf("previous view changed: got %+v, want %+v", again, missing)
				}

				shadow := one(current, strings.LastIndex(tc.source, tc.call)+len(tc.call)-1)
				if shadow.Form != pkg.Calls || current.Node(shadow.Owner).Name != "Shadow" || shadow.Direct != nil ||
					len(shadow.Bindings) != 0 || shadow.Status != pkg.StatusDynamic ||
					shadow.Finding == nil || shadow.Finding.Code != "dynamic_call" || shadow.Finding.ImportFailure != "" {
					t.Fatalf("shadowed call: %+v, finding %+v", shadow, shadow.Finding)
				}
				external := one(current, strings.Index(tc.source, `"π"`))
				if external.Form != pkg.Calls || external.Status != pkg.StatusResolved || external.Origin != pkg.OriginExternal ||
					external.Finding != nil || len(external.Bindings) != 0 {
					t.Fatalf("external call: %+v, finding %+v", external, external.Finding)
				}

				capture := one(current, strings.Index(tc.source, "return saved")+len("return "))
				if len(capture.Bindings) != 1 || capture.Bindings[0].Roles != ir.RoleRead|ir.RoleCapture ||
					current.Node(capture.Bindings[0].Target).QualifiedName != "Outer.saved" {
					t.Fatalf("capture: %+v", capture)
				}
				local := inspect.At(current, path, strings.LastIndex(tc.source, "saved"))
				if level == analysis.O1 {
					if len(local) != 0 {
						t.Fatalf("omitted local read: %+v", local)
					}
				} else if len(local) != 1 || len(local[0].Bindings) != 1 || local[0].Bindings[0].Roles != ir.RoleRead ||
					local[0].Bindings[0].Target != capture.Bindings[0].Target || local[0].Owner == capture.Owner {
					t.Fatalf("local read: %+v", local)
				}
			})
		}
	}
}

func compileQueryIR(t *testing.T, level analysis.Level, inputs ...Facts) ir.View {
	t.Helper()
	files := make(map[string]ir.Facts, len(inputs))
	for _, input := range inputs {
		files[input.Path] = *input.raw
	}
	plan := pipeline.Plan(level)
	scope := ir.NewAnalysisScope(files)
	scope.Resolution = scope.Resolution.WithGoModule("example.org/app")
	input, _ := frontend.Prepare(ir.NewSources(scope), plan)
	config := pipeline.Config{

		Limits: ir.Limits{Entities: 1000, Relations: 1000, Evidence: 1000, TypeSteps: 10000, FlowSteps: 10000},
	}
	return compileView(t, config, input)
}

// +case=Supplementing a base rebinds the clause in the new view only.
// Its direct import and source identity survive independently of its target.
// +link=component://docs/backend/README.md#按源码位置查询
func TestSemanticQueryHeritage(t *testing.T) {
	const js = "import {Base as Parent} from './base'; class Child extends Parent {}"
	extractor := newTestExtractor(t, nil)
	for _, tc := range []struct {
		ext, source, base, basis string
		form                     pkg.RelationKind
	}{
		{"go", `package app; import "example.org/app/lib"; type Child interface{lib.Base}`, "package lib; type Base interface{Run()}", "interface_embedding", pkg.Extends},
		{"py", "from .base import Base as Parent\nclass Child(Parent): pass\n", "class Base: pass\n", "extends", pkg.Extends},
		{"js", js, "export class Base {}", "extends", pkg.Extends},
		{"ts", js, "export class Base {}", "extends", pkg.Extends},
		{"tsx", "import type {Base as Parent} from './base'; class Child implements Parent {}", "export interface Base {}", "implements", pkg.Implements},
	} {
		path, lib := "lib/entry."+tc.ext, "lib/base."+tc.ext
		if tc.ext == "go" {
			path = "app.go"
		}
		entry := extractTestFacts(t, extractor, path, tc.source)
		base := extractTestFacts(t, extractor, lib, tc.base)
		pos := entry.raw.TypeRelations[0].Start
		if got := inspect.At(compileQueryIR(t, analysis.O0, entry, base), path, pos); len(got) != 0 {
			t.Fatalf("%s O0: %+v", path, got)
		}
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			t.Run(tc.ext+"/"+string(level), func(t *testing.T) {
				clause := func(v ir.View) inspect.Match {
					t.Helper()
					var matches []inspect.Match
					for _, m := range inspect.At(v, path, pos) {
						if m.Form == tc.form {
							matches = append(matches, m)
						}
					}
					if len(matches) != 1 || matches[0].Ordinal != 0 || v.Node(matches[0].Owner).Name != "Child" {
						t.Fatalf("clause: %+v", matches)
					}
					return matches[0]
				}
				old := compileQueryIR(t, level, entry)
				missing := clause(old)
				if missing.Origin != pkg.OriginUnknown || missing.Status != pkg.StatusUnresolved || len(missing.Bindings) != 0 ||
					missing.Finding == nil || missing.Finding.Code != "unresolved_type_relation" || missing.Finding.Resolution != missing.Resolution {
					t.Fatalf("missing base: %+v, finding %+v", missing, missing.Finding)
				}
				current := compileQueryIR(t, level, entry, base)
				got := clause(current)
				want := ir.UseBinding{Target: ir.DeclarationRef(lib, 0), Roles: ir.RoleType, Evidence: ir.Evidence{Basis: tc.basis, Confidence: pkg.Exact}}
				if got.Origin != pkg.OriginRepository || got.Status != pkg.StatusResolved || got.Finding != nil ||
					len(got.Bindings) != 1 || got.Bindings[0] != want || got.UseSite != missing.UseSite {
					t.Fatalf("resolved base: %+v, want %+v", got, want)
				}
				if tc.ext == "go" {
					if got.Name != "Base" || got.Receiver != "lib" || got.Direct != nil {
						t.Fatal(got)
					}
				} else if got.Name != "Parent" || got.Direct == nil || *got.Direct != ir.ImportItemRef(path, 0, 0) {
					t.Fatalf("direct import: %+v", got)
				}
				changed := clause(current)
				changed.Bindings[0].Basis = "changed"
				if changed.Direct != nil {
					*changed.Direct = ir.Ref{}
				}
				clause(old).Finding.Code = "changed"
				if !reflect.DeepEqual(clause(current), got) || !reflect.DeepEqual(clause(old), missing) {
					t.Fatal("query mutated a published view")
				}
			})
		}
	}
}

// +case=An external base, a builtin and an unsupported expression retain
// their ordinals. Only the unbound name gets a semantic clause diagnostic.
func TestSemanticQueryBaseOrigins(t *testing.T) {
	const path = "entry.py"
	const src = "from sdk import Parent\nclass Child(Parent, object, make(), Missing): pass\n"
	extractor := newTestExtractor(t, nil)
	entry := extractTestFacts(t, extractor, path, src)
	project := extractTestFacts(t, extractor, "pyproject.toml", "[project]\nname='app'\n")
	v := compileQueryIR(t, analysis.O2, project, entry)
	want := []pkg.Resolution{
		{Origin: pkg.OriginExternal, Status: pkg.StatusResolved},
		{Origin: pkg.OriginBuiltin, Status: pkg.StatusResolved},
		{Origin: pkg.OriginUnknown, Status: pkg.StatusUnsupported},
		{Origin: pkg.OriginUnknown, Status: pkg.StatusUnresolved},
	}
	var n int
	for id, span := range v.UseSpans(path) {
		u, finding := v.Use(path, id)
		if u.Form != pkg.Extends {
			continue
		}
		if n >= len(want) || u.Ordinal != n || u.Resolution != want[n] || len(u.Bindings) != 0 ||
			(finding != nil) != (u.Status == pkg.StatusUnresolved) {
			t.Fatalf("clause %d: %+v, finding %+v", n, u, finding)
		}
		if n == 0 {
			got := inspect.At(v, path, span.Start)
			if len(got) != 2 || got[0].Form != pkg.Extends || got[1].Form != pkg.UsesType {
				t.Fatalf("overlapping base and type reference: %+v", got)
			}
		}
		n++
	}
	if n != len(want) {
		t.Fatalf("got %d clauses, want %d", n, len(want))
	}
}
