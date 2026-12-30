package engine

import (
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
)

// +case=`Only admitted documents become endpoints of imports proposed during exploration.`
// +link=component://docs/analysis.md
func TestSourceMappingExploration(t *testing.T) {
	e := newTestExtractor(t, nil)
	use := extractTestFacts(t, e, "ui/tests/use.mjs", "import {work} from '../out/index.js'; export function run(){work()}")
	config := extractTestFacts(t, e, "ui/tsconfig.json", `{"compilerOptions":{"rootDir":"src","outDir":"out"}}`)
	paths := []string{"ui/src/index.ts"}
	resolver, err := NewImportResolver(paths, config)
	if err != nil {
		t.Fatal(err)
	}
	paths[0] = "ui/out/index.js"
	imp := use.Imports[0]
	match, ok := resolver.Resolve(use.Path, imp)
	if !ok || match.Document != use.Path || match.Confidence != pkg.Constrained || match.Basis != "typescript_output" || len(match.Targets) != 1 || match.Targets[0] != "ui/src/index.ts" {
		t.Fatal(match)
	}
	imp.Dynamic = true
	if _, ok := resolver.Resolve(use.Path, imp); ok {
		t.Fatal("evaluated dynamic import")
	}
	if _, ok := resolver.Resolve("use.py", use.Imports[0]); ok {
		t.Fatal("cross-language mapping")
	}
	if _, err := NewImportResolver([]string{"../outside.ts"}, config); err == nil {
		t.Fatal("accepted path outside snapshot")
	}
	if _, err := NewImportResolver(paths, config, config); err == nil {
		t.Fatal("duplicate configuration")
	}
	if _, err := NewImportResolver(paths, Facts{}); err == nil {
		t.Fatal("fabricated facts")
	}
	// Candidate names alone cannot provide graph endpoints.
	b, err := NewBatch("sparse", Options{Imports: []ImportResolution{match}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Add(use); err != nil {
		t.Fatal(err)
	}
	before, _, err := b.Analyze(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	src := extractTestFacts(t, e, "ui/src/index.ts", "export function work(){}")
	if err := b.Add(src); err != nil {
		t.Fatal(err)
	}
	after, _, err := b.Analyze(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	run := before.Find(use.Path, pkg.Function, "run")[0]
	if len(before.RelationsFrom(run.ID, pkg.Calls)) != 0 || len(after.RelationsFrom(run.ID, pkg.Calls)) != 1 {
		t.Fatal("candidate bound outside admitted snapshot or failed to rebind")
	}
}

// +case=`A newly supplied config rebinds cached imports, and a real emitted file takes precedence on later publication.`
func TestSourceMappingRebuild(t *testing.T) {
	e := newTestExtractor(t, nil)
	b, err := NewBatch("same", Options{})
	if err != nil {
		t.Fatal(err)
	}
	use := extractTestFacts(t, e, "use.mjs", "import {work} from './out/index.js'; export function run(){work()}")
	src := extractTestFacts(t, e, "src/index.ts", "export function work(){}")
	config := extractTestFacts(t, e, "tsconfig.json", `{"compilerOptions":{"rootDir":"src","outDir":"out"}}`)
	js := extractTestFacts(t, e, "out/index.js", "export function work(){}")
	build := func(facts ...Facts) *graph.Graph {
		t.Helper()
		if err := b.Add(facts...); err != nil {
			t.Fatal(err)
		}
		g, _, err := b.Analyze(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	before := build(use, src)
	mapped := build(config)
	direct := build(js)
	run := before.Find(use.Path, pkg.Function, "run")[0]
	if len(before.RelationsFrom(run.ID, pkg.Calls)) != 0 {
		t.Fatal("inferred layout without config")
	}
	for g, want := range map[*graph.Graph]string{mapped: src.Path, direct: js.Path} {
		edges := g.RelationsFrom(run.ID, pkg.Calls)
		if len(edges) != 1 {
			t.Fatalf("expected unique call: %+v", edges)
		}
		target, ok := g.Node(edges[0].Target)
		if !ok || target.Location.Path != want {
			t.Fatalf("expected %s got %+v", want, target)
		}
	}
}

// +case=The compiler matches nested directory globs and chooses the output
// extension. An explicit file still wins over an exclusion.
// +link=component://docs/frontend/README.md
func TestTypeScriptOutputSources(t *testing.T) {
	e := newTestExtractor(t, nil)
	cfg := extractTestFacts(t, e, "app/tsconfig.json", `{
 // JSONC and normalized paths use TypeScript config semantics.
 "compilerOptions":{"rootDir":"./src","outDir":"tmp/../out","jsx":"preserve",},
 "files":["src/a/public/test/keep.ts"],
 "include":["src/**/public/**/*"],
 "exclude":["src/**/public/test/**/*"]}`)
	paths := []string{"app/src/a/public/ui/view.tsx", "app/src/a/public/test/keep.ts", "app/src/a/public/test/skip.ts", "app/src/a/public/a.d.ts", "app/src/a/public/a.mts", "app/src/a/public/a.cts", "app/src/a/private/b.ts"}
	r, err := NewImportResolver(paths, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for spec, want := range map[string]string{
		"ui/view.jsx": paths[0], "ui/view.js": "", "test/keep.js": paths[1], "test/skip.js": "",
		"a.d.js": "", "a.mjs": paths[4], "a.cjs": paths[5],
	} {
		m, ok := r.Resolve("app/main.mjs", FactImport{Path: "./out/a/public/" + spec})
		if ok != (want != "") || ok && (len(m.Targets) != 1 || m.Targets[0] != want) {
			t.Errorf("%s: got %+v, want %q", spec, m, want)
		}
	}
	if _, ok := r.Resolve("app/main.mjs", FactImport{Path: "./out/a/private/b.js"}); ok {
		t.Error("matched a path outside the include pattern")
	}
}

// +case=Only relative emit layouts in the snapshot supply source mappings.
// +link=component://docs/frontend/README.md
func TestTSConfigBoundaries(t *testing.T) {
	e := newTestExtractor(t, nil)
	for _, source := range []string{
		`{"compilerOptions":{"rootDir":"/src/app/src","outDir":"out"}}`,
		`{"compilerOptions":{"rootDir":"src","outDir":"/src/app/out"}}`,
		`{"compilerOptions":{"rootDir":"../../src/app/src","outDir":"out"}}`,
		`{"compilerOptions":{"rootDir":"src","outDir":"out","noEmit":true}}`,
		`{"extends":"./base.json","compilerOptions":{"rootDir":"src","outDir":"out"}}`,
	} {
		f := extractTestFacts(t, e, "app/tsconfig.json", source)
		r, err := NewImportResolver([]string{"app/src/a.ts"}, f)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := r.Resolve("app/main.ts", FactImport{Path: "./out/a.js"}); ok {
			t.Errorf("unexpected output mapping from %s", source)
		}
	}
	if _, err := e.Extract(t.Context(), Document{Path: "app/tsconfig.json", Content: []byte(`{"compilerOptions":{`)}); err == nil {
		t.Error("accepted truncated tsconfig")
	}
}
