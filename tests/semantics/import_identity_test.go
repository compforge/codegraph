package semantics_test

import (
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=A function-local import shadows the module import even when both files export the same name.
// +link=component://docs/compiler/README.md
func TestPythonImportIdentity(t *testing.T) {
	for _, tc := range []struct{ name, outer, inner, use string }{
		{"direct", "from first import run", "from second import run", "run"},
		{"alias", "from first import run as f", "from second import run as f", "f"},
		{"namespace", "import first as lib", "import second as lib", "lib.run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.outer + "\ndef outer(): return " + tc.use + "()\ndef inner():\n    " + tc.inner + "\n    return " + tc.use + "()\ndef after(): return " + tc.use + "\n"
			g, _, err := cg.Build(t.Context(), "import", []cg.Document{
				{Path: "app.py", Content: []byte(src)},
				{Path: "first.py", Content: []byte("def run(): return 1\n")},
				{Path: "second.py", Content: []byte("def run(): return 2\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"outer": "first.py", "inner": "second.py", "after": "first.py"}
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls && edge.Kind != cg.Reads {
					continue
				}
				owner, _ := g.Node(edge.Source)
				target, _ := g.Node(edge.Target)
				if target.Name != "run" {
					continue
				}
				kind := cg.Calls
				if owner.Name == "after" {
					kind = cg.Reads
				}
				if want[owner.Name] != target.Location.Path || edge.Kind != kind {
					t.Errorf("%s %s %s, want %s %s", owner.Name, edge.Kind, target.Location.Path, kind, want[owner.Name])
					continue
				}
				delete(want, owner.Name)
			}
			if len(want) > 0 {
				t.Fatal("missing targets", want)
			}
		})
	}
}

// +case=A parameter that shadows a namespace import cannot supply a cross-file base class.
func TestShadowedHeritageImport(t *testing.T) {
	for _, src := range []string{
		`import * as lib from './base'; function make(lib: any) { class Child extends lib.Base {} }`,
		`import {Base} from './base'; function make(Base: any) { class Child extends Base {} }`,
	} {
		g, _, err := cg.Build(t.Context(), "shadow", []cg.Document{
			{Path: "app.ts", Content: []byte(src)},
			{Path: "base.ts", Content: []byte("export class Base {}")},
		}, cg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		for _, edge := range g.Relations() {
			if edge.Kind == cg.Extends {
				t.Errorf("shadowed import in %s: %+v", src, edge)
			}
		}
	}
}

// +case=An imported constructor hides a module-level class with the same name.
func TestPythonImportedConstructor(t *testing.T) {
	g, _, err := cg.Build(t.Context(), "shadow", []cg.Document{
		{Path: "app.py", Content: []byte("class Box: pass\ndef make():\n    from lib import Box\n    return Box()\n")},
		{Path: "lib.py", Content: []byte("class Box: pass\n")},
	}, cg.Options{Admission: cg.AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for _, edge := range g.Relations() {
		if edge.Kind == cg.Calls {
			target, _ := g.Node(edge.Target)
			calls = append(calls, target.Location.Path)
		}
	}
	if len(calls) != 1 || calls[0] != "lib.py" {
		t.Fatalf("Box() targets %v, want only lib.py", calls)
	}
}

// +case=Loading a Python submodule does not bind the parent name to that submodule.
func TestPythonDottedImportIdentity(t *testing.T) {
	g, report, err := cg.Build(t.Context(), "dotted", []cg.Document{
		{Path: "app.py", Content: []byte("import lib.tools\ndef parent(): return lib\ndef member(): return lib.run\n")},
		{Path: "lib/tools.py", Content: []byte("def run(): pass\n")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.RelationsFrom(cg.DocumentID("app.py"), cg.Imports)) != 1 {
		t.Fatal("missing loaded submodule", report)
	}
	for _, edge := range g.Relations() {
		if edge.Kind == cg.Reads || edge.Kind == cg.Aliases {
			t.Errorf("unexpected binding to lib.tools: %+v", edge)
		}
	}
	for _, d := range report.Diagnostics {
		if d.Message == "run" && d.Reason == "import_target_unknown" {
			return
		}
	}
	t.Fatal("missing unresolved namespace member", report.Diagnostics)
}
