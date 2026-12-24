package codegraph

import (
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/inspect"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language"
	"github.com/compforge/codegraph/internal/pass/pipeline"
)

// +case=Adding the missing module rebinds just the imported call. The shadowed
// call stays dynamic and the previous view retains its diagnostic.
// +link=component://docs/backend.md#按源码位置查询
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
		for _, level := range []AnalysisLevel{O1, O2} {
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
				if missing.Form != Calls || missing.Origin != OriginUnknown || missing.Status != StatusUnresolved || len(missing.Bindings) != 0 ||
					missing.Gap == nil || missing.Gap.Code != "unresolved_call" || missing.Gap.Span != missing.Span || missing.Gap.Path != path {
					t.Fatalf("missing module: %+v, gap %+v", missing, missing.Gap)
				}

				current := compileQueryIR(t, level, tc.manifest, entry, lib)
				call := one(current, pos)
				if call.Form != Calls || current.Entity(call.Owner).Name != "Entry" || current.File(path).Text(call.Span) != tc.call ||
					call.Status != StatusResolved || call.Origin != OriginRepository || call.Gap != nil || len(call.Bindings) != 1 {
					t.Fatalf("rebound call: %+v", call)
				}
				basis := "imported_binding"
				if tc.ext == "go" {
					basis = "imported_function"
					if call.Receiver != "renamed" || call.Name != "Run" || call.Direct != nil {
						t.Fatalf("qualified call: %+v", call)
					}
				} else if call.Name != "Work" || call.Direct == nil || *call.Direct != ir.ImportItemRef(path, 0, 0) ||
					missing.Gap.Reason != "import_target_unknown" || missing.Gap.ImportFailure != "module_not_loaded" {
					t.Fatalf("named import: %+v, prior gap %+v", call, missing.Gap)
				}
				want := ir.UseBinding{Target: ir.DeclarationRef(tc.libPath, 0), Roles: ir.RoleCall, Confidence: Exact, Basis: basis}
				if call.Bindings[0] != want || !reflect.DeepEqual(call.UseSite, missing.UseSite) {
					t.Fatalf("rebind: old %+v, new %+v, want proof %+v", missing, call, want)
				}

				if again := one(old, pos); !reflect.DeepEqual(again, missing) {
					t.Fatalf("previous view changed: got %+v, want %+v", again, missing)
				}

				shadow := one(current, strings.LastIndex(tc.source, tc.call)+len(tc.call)-1)
				if shadow.Form != Calls || current.Entity(shadow.Owner).Name != "Shadow" || shadow.Direct != nil ||
					len(shadow.Bindings) != 0 || shadow.Status != StatusDynamic ||
					shadow.Gap == nil || shadow.Gap.Code != "dynamic_call" || shadow.Gap.ImportFailure != "" {
					t.Fatalf("shadowed call: %+v, gap %+v", shadow, shadow.Gap)
				}
				external := one(current, strings.Index(tc.source, `"π"`))
				if external.Form != Calls || external.Status != StatusResolved || external.Origin != OriginExternal ||
					external.Gap != nil || len(external.Bindings) != 0 {
					t.Fatalf("external call: %+v, gap %+v", external, external.Gap)
				}

				capture := one(current, strings.Index(tc.source, "return saved")+len("return "))
				if len(capture.Bindings) != 1 || capture.Bindings[0].Roles != ir.RoleRead|ir.RoleCapture ||
					current.Entity(capture.Bindings[0].Target).QualifiedName != "Outer.saved" {
					t.Fatalf("capture: %+v", capture)
				}
				local := inspect.At(current, path, strings.LastIndex(tc.source, "saved"))
				if level == O1 {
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

func compileQueryIR(t *testing.T, level AnalysisLevel, inputs ...Facts) ir.View {
	t.Helper()
	files := make(map[string]ir.Facts, len(inputs))
	for _, input := range inputs {
		files[input.Path] = *input.raw
	}
	plan := pipeline.Plan(level)
	scope, _ := language.Prepare(ir.NewBuildScope(files, "example.org/app"), plan)
	config := pipeline.Config{
		Plan: plan, Lookup: language.Lookup,
		Limits: ir.Limits{Entities: 1000, Relations: 1000, Evidence: 1000, TypeSteps: 10000, FlowSteps: 10000},
	}
	result, err := config.Compile(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	return result.IR
}
