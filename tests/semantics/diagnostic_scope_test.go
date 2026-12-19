package semantics_test

import (
	"context"
	"testing"

	"github.com/compforge/codegraph"
)

// +case=Only the unresolved reference at the callee token is redundant.
func TestNestedCallGaps(t *testing.T) {
	for _, tc := range []struct{ path, source string }{
		{"app.py", "def entry(): return outer(inner(missing), outer)\n"},
		{"app.ts", "function entry(){return outer(inner(missing), outer)}"},
		{"app.go", "package app; func entry(){outer(inner(missing), outer)}"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			g, r, err := codegraph.Build(context.Background(), "nested", []codegraph.Document{{Path: tc.path, Content: []byte(tc.source)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			var calls, refs int
			for _, d := range r.Diagnostics {
				switch d.Code {
				case "unresolved_call":
					calls++
				case "unresolved_reference":
					refs++
					if d.Message != "missing" && d.Message != "outer" {
						t.Fatal(d)
					}
				}
			}
			if calls != 2 || refs != 2 || len(query(t, g, `MATCH (n:CallSite) RETURN n`, nil)) != 2 {
				t.Fatal(r)
			}
		})
	}
}

// +case=External chains and language globals leave raw source occurrences but local shadows still bind.
func TestExternalAndBuiltinNames(t *testing.T) {
	for _, tc := range []struct{ path, source, manifest, metadata, shadow string }{
		{"app.py", `import vendor
@vendor.mark.case("x")
def entry():
    return str(len(vendor.tools.read()))
def shadow(str):
    return str()
`, "pyproject.toml", "[project]\nname='sample'\n", "str"},
		{"app.ts", `import * as vendor from "vendor";
function entry(){return JSON.stringify(new Error(vendor.tools.read()))}
function shadow(Error:()=>void){Error()}`, "package.json", `{"name":"app"}`, "Error"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			_, r, err := codegraph.Build(context.Background(), "globals", []codegraph.Document{{Path: tc.path, Content: []byte(tc.source)}, {Path: tc.manifest, Content: []byte(tc.metadata)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if r.Analysis.RawUses < 5 || r.Analysis.Uses != 1 || len(r.Diagnostics) != 1 || r.Diagnostics[0].Message != tc.shadow {
				t.Fatal(r)
			}
		})
	}
}

// +case=Only properties proven on every remaining alternative belong to the library.
func TestSettledPropertyDiagnostics(t *testing.T) {
	_, report, err := codegraph.Build(t.Context(), "settled", []codegraph.Document{{Path: "app.ts", Content: []byte(`
function read(x:PromiseSettledResult<number>){
	if(x.status==="fulfilled") return x.value
	return x.reason
}
function unsafe(x:PromiseSettledResult<number>){return x.value}
`)}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var missing int
	for _, d := range report.Diagnostics {
		if d.Code != "unresolved_reference" {
			continue
		}
		switch d.Message {
		case "value":
			missing++
		case "status", "reason":
			t.Error(d)
		}
	}
	if missing != 1 {
		t.Fatal(report.Diagnostics)
	}
}

func TestGoPackageSpelling(t *testing.T) {
	g, r, err := codegraph.Build(context.Background(), "aliases", []codegraph.Document{
		{Path: "main.go", Content: []byte(`package app
import (
    "gopkg.in/yaml.v3"
    "example.org/go-toml/v2"
    "example.org/go-lib/v3"
    "local.dev/app/other"
)
func entry(){yaml.Decode();toml.Decode();lib.Run()}
`)},
		{Path: "other/lib.go", Content: []byte("package lib; func Run(){}")},
	}, codegraph.Options{ModulePath: "local.dev/app"})
	if err != nil || len(r.Diagnostics) != 0 || len(query(t, g, `MATCH ()-[:calls]->(:Function {name:'Run'}) RETURN 1`, nil)) != 1 {
		t.Fatal(err, r)
	}
}

// +case=Only the nearest Python project supplies sibling package roots. Existing JS targets outrank TypeScript fallbacks.
func TestProjectImportTargets(t *testing.T) {
	for _, tc := range []struct{ app, source, target, other, lib string }{
		{"pkg/tests/use.py", "from lib import work\ndef entry(): return work()\n", "pkg/src/lib.py", "elsewhere/lib.py", "def work(): pass\n"},
		{"app.ts", "import {work} from './lib.js'; function entry(){work()}", "lib.ts", "other/lib.ts", "export function work(){}"},
		{"app.ts", "import {work} from './lib.js'; function entry(){work()}", "lib.js", "lib.ts", "export function work(){}"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			g, r, err := codegraph.Build(context.Background(), "project", []codegraph.Document{
				{Path: tc.app, Content: []byte(tc.source)}, {Path: tc.target, Content: []byte(tc.lib)}, {Path: tc.other, Content: []byte(tc.lib)},
				{Path: "pkg/pyproject.toml", Content: []byte("[project]\nname='sample'\n")},
			}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH ()-[:calls]->(target:Function {name:'work'}) RETURN target`, nil)
			if len(rows) != 1 || rows[0]["target"].(codegraph.Node).Location.Path != tc.target || hasDiagnostic(r, "unresolved_import") {
				t.Fatal(rows, r)
			}
		})
	}
}
