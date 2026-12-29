package semantics_test

import (
	"context"
	"testing"

	"github.com/compforge/codegraph"
)

// +case:id=external-import-budget,expect=External uses stay navigable without spending the semantic use budget
func TestExternalImportBudget(t *testing.T) {
	for _, tc := range []struct{ file, source, manifest, metadata string }{
		{"app.go", `package app
import (
    "os"
    "testing"
    dep "example.net/external"
)
type Reader interface{dep.Reader}
func run(t *testing.T){ os.Exit(dep.Code); t.Fatal(dep.New().Value) }
`, "go.mod", "module example.org/app\n"},
		{"app.py", "import os as sysos\nfrom vendor import start as run\ndef entry():\n    run(sysos.getcwd())\n", "pyproject.toml", "[project]\nname = 'sample'\n"},
		{"app.ts", "import * as p from 'node:path'; import {run as start} from '@vendor/sdk'; function entry(arg: import('@vendor/sdk').Options){ start(p.resolve()); }", "package.json", `{"name":"sample"}`},
	} {
		t.Run(tc.file, func(t *testing.T) {
			docs := []codegraph.Document{{Path: tc.file, Content: []byte(tc.source)}, {Path: tc.manifest, Content: []byte(tc.metadata)}}
			g, report, err := codegraph.Analyze(context.Background(), "external", docs, codegraph.Options{Resources: codegraph.ResourcePolicy{Analysis: codegraph.AnalysisLimits{Uses: 1}}})
			if err != nil {
				t.Fatal(err)
			}
			if report.Analysis.RawUses < 2 || report.Analysis.Uses != 0 || hasDiagnostic(report, "unresolved_import") || hasDiagnostic(report, "unresolved_import_binding") {
				t.Fatalf("%+v", report)
			}
			if len(query(t, g, `MATCH (i:Import) RETURN i`, nil)) < 2 || len(query(t, g, `MATCH (c:CallSite) RETURN c`, nil)) < 2 {
				t.Fatal("lost source occurrences")
			}
		})
	}
}

// +case:id=repository-import-rebind,expect=Local arguments and shadowed receivers bind and a supplied module reactivates its callers
func TestRepositoryImportRebind(t *testing.T) {
	ctx := context.Background()
	b, report, err := buildTestBuilder(ctx, "scope", []codegraph.Document{
		{Path: "go.mod", Content: []byte("module example.org/app\n")},
		{Path: "app.go", Content: []byte(`package app
import (
  "example.org/lib"
  "example.org/app/missing"
)
type Local struct{}
func (Local) Work(){}
func arg() int {return 1}
func entry(){ lib.Run(arg()); missing.Call() }
func shadow(lib Local){ lib.Work() }
`)},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasDiagnostic(report, "unresolved_import") || !hasDiagnostic(report, "unresolved_call") {
		t.Fatal(report)
	}
	before := b.Result()
	if len(query(t, before, `MATCH ()-[:calls]->(:Function {name:'arg'}) RETURN 1`, nil)) != 1 ||
		len(query(t, before, `MATCH ()-[:calls]->(:Method {name:'Work'}) RETURN 1`, nil)) != 1 {
		t.Fatal(report)
	}
	if err := b.AddDocuments(ctx, codegraph.Document{Path: "lib/go.mod", Content: []byte("module example.org/lib\n")}, codegraph.Document{Path: "lib/lib.go", Content: []byte("package lib; func Run(n int){}")}); err != nil {
		t.Fatal(err)
	}
	after, err := b.Wait(ctx)
	if err != nil || after.Analysis.Uses <= report.Analysis.Uses || len(query(t, b.Result(), `MATCH ()-[:calls]->(:Function {name:'Run'}) RETURN 1`, nil)) != 1 {
		t.Fatal(after, err)
	}
}

func TestExternalImportShadow(t *testing.T) {
	for _, tc := range []struct{ file, source, manifest, metadata string }{
		{"app.py", "from vendor import run\ndef shadow(run):\n    run()\n", "pyproject.toml", "[project]\nname = 'sample'\n"},
		{"app.ts", "import {run} from 'vendor'; function shadow(run:()=>void){run()}", "package.json", `{"name":"sample"}`},
	} {
		_, report, err := codegraph.Analyze(context.Background(), "shadow", []codegraph.Document{{Path: tc.file, Content: []byte(tc.source)}, {Path: tc.manifest, Content: []byte(tc.metadata)}}, codegraph.Options{})
		if err != nil || report.Analysis.Uses == 0 || (!hasDiagnostic(report, "dynamic_call") && !hasDiagnostic(report, "unresolved_call")) || hasDiagnostic(report, "unresolved_import") {
			t.Fatal(tc.file, report, err)
		}
	}
}

// +case:id=local-package-boundaries,expect=Repository package names and gitlink targets stay in scope
func TestLocalPackageBoundaries(t *testing.T) {
	g, report, err := codegraph.Analyze(context.Background(), "local", []codegraph.Document{
		{Path: "pyproject.toml", Content: []byte("[project]\nname = 'app'\n")},
		{Path: "app.py", Content: []byte("import sdk.client\n")},
		{Path: "sdk", Gitlink: "0123456789012345678901234567890123456789"},
		{Path: "package.json", Content: []byte(`{"name":"app"}`)},
		{Path: "ui/package.json", Content: []byte(`{"name":"@local/ui"}`)},
		{Path: "app.ts", Content: []byte("import '@local/ui/button'; import '@external/ui';")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.RelationsFrom(codegraph.DocumentID("app.py"), codegraph.Imports)) != 1 {
		t.Fatal(report)
	}
	var missing []string
	for _, d := range report.Gaps() {
		if d.Code == "unresolved_import" {
			missing = append(missing, d.Message)
		}
	}
	if len(missing) != 1 || missing[0] != "@local/ui/button" {
		t.Fatal(report)
	}
}
