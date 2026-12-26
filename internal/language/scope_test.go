package language_test

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language"
)

// +case=The same extraction can be external in one snapshot and local in
// another. Package shadowing adds references only to the second snapshot.
// +link=component://docs/ir.md#事实的生命周期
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
		scope, issues := language.Prepare(ir.NewBuildScope(files, ""), ir.AnalysisPlan{})
		if len(issues) != 0 {
			t.Fatal(issues)
		}
		return scope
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
