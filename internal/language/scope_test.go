package language_test

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language"
	"github.com/compforge/codegraph/internal/language/adapters"
)

// +case=The same extraction can be external in one snapshot and local in
// another. Package shadowing adds references only to the second snapshot.
// +link=component://docs/compiler/ir.md#事实的生命周期
func TestSnapshotResolution(t *testing.T) {
	extract := func(path, src string) ir.Facts {
		t.Helper()
		f, err := frontend.Extract(t.Context(), path, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	const path = "app.go"
	app := extract(path, `package app
import "example.org/lib"
func run(){ lib.Run(len("abc")) }`)
	files := map[string]ir.Facts{path: app, "go.mod": extract("go.mod", "module example.org/app\n")}
	prepare := func(files map[string]ir.Facts) ir.BuildScope {
		t.Helper()
		input, issues := language.Prepare(ir.NewBuildScope(files), ir.AnalysisPlan{})
		if len(issues) != 0 {
			t.Fatal(issues)
		}
		return input.Scope
	}
	before := prepare(files)
	expanded := maps.Clone(files)
	expanded["lib/go.mod"] = extract("lib/go.mod", "module example.org/lib\n")
	expanded["lib/lib.go"] = extract("lib/lib.go", "package lib; func Run(int){}")
	expanded["shadow.go"] = extract("shadow.go", "package app; func len(string) int { return 1 }")
	after := prepare(expanded)

	canResolveRun := func(scope ir.BuildScope) bool {
		for call := range scope.Resolution.CandidateCalls(app) {
			if call.Name == "Run" {
				return true
			}
		}
		return false
	}
	for _, scope := range []ir.BuildScope{before, prepare(files)} {
		if !scope.Resolution.ExternalImport(path, 0) || canResolveRun(scope) {
			t.Fatal("missing module should stay outside repository lookup")
		}
	}
	if after.Resolution.ExternalImport(path, 0) || !canResolveRun(after) {
		t.Fatal("supplied module did not enter repository lookup")
	}
	hasLen := func(f ir.Facts) bool {
		return slices.ContainsFunc(f.References, func(r ir.Reference) bool { return r.Name == "len" })
	}
	if !hasLen(after.Files[path]) || hasLen(before.Files[path]) || hasLen(expanded[path]) || hasLen(files[path]) {
		t.Fatal("package-level shadowing crossed snapshot boundaries")
	}
}

// +case=Project configuration precedes preparation even when its unit
// sorts last. Dialects share one environment while retaining their tags.
// +link=component://docs/frontend/README.md
func TestPrepareUnits(t *testing.T) {
	scope := ir.NewBuildScope(map[string]ir.Facts{
		"a": {Language: "dialect"}, "b": {Language: "base"}, "z": {Language: "project"},
	})
	for _, structure := range []bool{true, false} {
		var events []string
		registry := language.Registry(func(name string) adapters.Adapter {
			switch name {
			case "dialect":
				return adapters.Adapter{CompileAs: "base"}
			case "project":
				return adapters.Adapter{Configure: func(_ *ir.BuildScope, paths []string) []ir.Gap {
					events = append(events, paths...)
					return nil
				}}
			case "base":
				return adapters.Adapter{Prepare: func(s *ir.BuildScope, paths []string) {
					if s.Files["a"].Language != "dialect" || len(s.Files) != 3 {
						t.Fatal("missing snapshot or dialect")
					}
					events = append(events, paths...)
				}}
			default:
				t.Fatalf("unexpected adapter %q", name)
				return adapters.Adapter{}
			}
		})
		input, _ := registry.Prepare(scope, ir.AnalysisPlan{StructureOnly: structure})
		want := []string{"z"}
		if !structure {
			want = append(want, "a", "b")
		}
		if !slices.Equal(events, want) || len(input.Units) != 2 || !slices.Equal(input.Units[0].Paths, []string{"a", "b"}) {
			t.Fatalf("structure=%t events=%v units=%v", structure, events, input.Units)
		}
	}
}

// +case=An isolated go.mod still overrides the caller's root at O0.
// +link=component://docs/compiler/ir.md#事实的生命周期
func TestManifestOnlyScope(t *testing.T) {
	f, err := frontend.Extract(t.Context(), "go.mod", []byte("module example.org/actual\n"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	scope := ir.NewBuildScope(map[string]ir.Facts{f.Path: f})
	scope.Resolution = scope.Resolution.WithGoModule("example.org/hint")
	input, gaps := language.Prepare(scope, ir.AnalysisPlan{StructureOnly: true})
	if len(gaps) != 1 || gaps[0].Code != "conflicting_module_context" || input.Scope.Resolution.GoModules["."] != "example.org/actual" || scope.Resolution.GoModules["."] != "example.org/hint" {
		t.Fatalf("configuration=%v original=%v gaps=%v", input.Scope.Resolution.GoModules, scope.Resolution.GoModules, gaps)
	}
}
