package semantics_test

import (
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case:id=manifest_imports,expect=`Single-package and cross-package imports bind through exports to the actual declaration, including imports of emitted JS from tests.`
func TestManifestImports(t *testing.T) {
	for _, tc := range []struct{ name, importer, spec, pkg, config, basis string }{
		{"self", "lib/client.ts", "@example/core", `{"name":"@example/core","exports":"./src/index.ts"}`, "", "package_entry"},
		{"subpath", "client/a.ts", "@example/core/ui", `{"name":"@example/core","exports":{"./ui":"./src/index.js"}}`, "", "package_entry"},
		{"main", "client/a.js", "core", `{"name":"core","main":"src/index.ts"}`, "", "package_entry"},
		{"module", "client/a.js", "core", `{"name":"core","module":"./src/index.ts"}`, "", "package_entry"},
		{"output", "lib/tests/a.mjs", "../dist/index.js", "", "lib/tsconfig.json", "typescript_output"},
		{"package output", "client/a.ts", "core", `{"name":"core","exports":"./dist/index.js"}`, "lib/tsconfig.json", "typescript_output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := []cg.Document{
				{Path: tc.importer, Content: []byte("import {work} from '" + tc.spec + "'; export function run(){return work()}")},
				{Path: "lib/src/index.ts", Content: []byte("export {work} from './work.js'")},
				{Path: "lib/src/work.ts", Content: []byte("export function work(){return 1}")},
			}
			if tc.pkg != "" {
				docs = append(docs, cg.Document{Path: "lib/package.json", Content: []byte(tc.pkg)})
			}
			if tc.config != "" {
				docs = append(docs, cg.Document{Path: tc.config, Content: []byte(`{"compilerOptions":{"rootDir":"src","outDir":"dist"},"include":["src/**/*.ts"]}`)})
			}
			g, r, err := cg.Build(t.Context(), "repo", docs, cg.Options{Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			var call, proof bool
			for _, edge := range g.Relations() {
				if edge.Kind == cg.Calls {
					target, _ := g.Node(edge.Target)
					call = target.Name == "work" && target.Location.Path == "lib/src/work.ts" && edge.Confidence == cg.Constrained
				}
				if edge.Kind == cg.Imports {
					for _, ev := range edge.Evidence {
						if ev.Basis == tc.basis && ev.Confidence == cg.Constrained {
							proof = true
						}
					}
				}
			}
			if !call || !proof || hasDiagnostic(r, "unresolved_import_binding") {
				t.Fatalf("call=%t proof=%t gaps=%+v", call, proof, r.Diagnostics)
			}
		})
	}
}

func TestSourceMappingBoundaries(t *testing.T) {
	const config = `{"compilerOptions":{"rootDir":"src","outDir":"dist"}}`
	const named = `{"name":"core","exports":"./src/index.ts"}`
	for _, tc := range []struct{ name, spec, pkg, config, extra string }{
		{"duplicate identity", "core", named, "", "other/package.json"},
		{"blocked subpath", "core/src/index", named, "", ""},
		{"ambiguous conditions", "core", `{"name":"core","exports":{"import":"./src/index.ts","require":"./src/other.ts"}}`, "", ""},
		{"null export", "core", `{"name":"core","exports":null,"main":"./src/index.ts"}`, "", ""},
		{"escape", "core", `{"name":"core","exports":"./../lib/src/index.ts"}`, "", ""},
		{"duplicate source", "./dist/index.js", "", config, "lib/src/index.tsx"},
		{"inherited config", "./dist/index.js", "", `{"extends":"./base","compilerOptions":{"rootDir":"src","outDir":"dist"}}`, ""},
		{"no config", "./dist/index.js", "", "", ""},
		{"excluded", "./dist/index.js", "", `{"compilerOptions":{"rootDir":"src","outDir":"dist"},"exclude":["src/**/*.ts"]}`, ""},
		{"no emit", "./dist/index.js", "", `{"compilerOptions":{"rootDir":"src","outDir":"dist","noEmit":true}}`, ""},
		{"disabled by caller", "core", named, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := []cg.Document{{Path: "lib/use.mjs", Content: []byte("import {work} from '" + tc.spec + "'; export function run(){return work()}")},
				{Path: "lib/src/index.ts", Content: []byte("export function work(){}")}}
			if tc.pkg != "" {
				docs = append(docs, cg.Document{Path: "lib/package.json", Content: []byte(tc.pkg)})
			}
			if tc.config != "" {
				docs = append(docs, cg.Document{Path: "lib/tsconfig.json", Content: []byte(tc.config)})
			}
			if tc.extra != "" {
				content := "export function work(){}"
				if tc.extra == "other/package.json" {
					content = named
				}
				docs = append(docs, cg.Document{Path: tc.extra, Content: []byte(content)})
			}
			var opts cg.Options
			if tc.name == "disabled by caller" {
				e, err := cg.NewExtractor(cg.ExtractionOptions{})
				if err != nil {
					t.Fatal(err)
				}
				f, err := e.Extract(t.Context(), docs[0])
				if err != nil {
					t.Fatal(err)
				}
				opts.ResolutionContext.Imports = []cg.ImportResolution{{Document: f.Path, Import: f.Imports[0], Confidence: cg.Exact}}
			}
			g, r, err := cg.Build(t.Context(), "boundaries", docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			if !hasDiagnostic(r, "unresolved_import") {
				t.Fatalf("lost unresolved import: %+v", r.Diagnostics)
			}
			for _, edge := range g.Relations() {
				if edge.Kind == cg.Calls {
					t.Fatalf("invented call %+v", edge)
				}
			}
		})
	}
}

// +case=An explicit resolution, even an empty one, takes priority over
// treating an import as an opaque package key.
// +link=component://docs/analysis.md#索引签名
func TestManifestIndexKey(t *testing.T) {
	docs := []cg.Document{
		{Path: "app.ts", Content: []byte(`import {key} from "external-sdk"
import type {Row} from "./model"
export function run(rows:Record<string,Row>){rows[key]?.save()}`)},
		{Path: "model.ts", Content: []byte("export class Row {save(){}}")},
		{Path: "package.json", Content: []byte(`{"name":"app"}`)},
	}
	extractor, err := cg.NewExtractor(cg.ExtractionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := extractor.Extract(t.Context(), docs[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, mapped := range []bool{false, true} {
		var opts cg.Options
		if mapped {
			opts.ResolutionContext.Imports = []cg.ImportResolution{{Document: f.Path, Import: f.Imports[0], Confidence: cg.Exact}}
		}
		g, _, err := cg.Build(t.Context(), "index", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		for _, edge := range g.Relations() {
			if edge.Kind == cg.Calls {
				target, _ := g.Node(edge.Target)
				if target.QualifiedName != "Row.save" || edge.Confidence != cg.Constrained {
					t.Fatalf("unexpected dispatch %+v", edge)
				}
				calls++
			}
		}
		if mapped && calls != 0 || !mapped && calls != 1 {
			t.Fatalf("mapped=%t: got %d calls", mapped, calls)
		}
	}
}
