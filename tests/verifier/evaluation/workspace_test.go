package evaluation_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

type workspaceEntry struct {
	Path  string
	Basis string
}

// +spec=Only admitted files owned by the named workspace can supply an entry.
// An explicit tsconfig path takes precedence over the package's published entry.
// +link=component://docs/verifier/typescript.md#输入与独立参照
func workspaceEntries(root, profile string, docs []cg.Document, paths map[string]string) (map[string]string, map[string]workspaceEntry, error) {
	var config struct{ Workspaces []string }
	data, err := os.ReadFile(profile)
	if err != nil {
		return nil, nil, err
	}
	if err = json.Unmarshal(data, &config); err != nil {
		return nil, nil, err
	}
	owners := map[string]string{}
	entries := map[string]workspaceEntry{}
	for _, dir := range config.Workspaces {
		if !fs.ValidPath(dir) {
			return nil, nil, fmt.Errorf("invalid workspace %q", dir)
		}
		for _, doc := range docs {
			if (dir == "." || strings.HasPrefix(doc.Path, dir+"/")) && (owners[doc.Path] == "." || len(dir) > len(owners[doc.Path])) {
				owners[doc.Path] = dir
			}
		}
	}
	seen := map[string]bool{}
	for _, dir := range config.Workspaces {
		var pkg struct {
			Name    string
			Exports any
		}
		data, err := os.ReadFile(path.Join(root, dir, "package.json"))
		if err != nil {
			return nil, nil, err
		}
		if err = json.Unmarshal(data, &pkg); err != nil {
			return nil, nil, err
		}
		if pkg.Name == "" {
			continue
		}
		if seen[pkg.Name] {
			return nil, nil, fmt.Errorf("duplicate workspace package %q", pkg.Name)
		}
		seen[pkg.Name] = true
		for name, file := range paths {
			if (name == pkg.Name || strings.HasPrefix(name, pkg.Name+"/")) && owners[file] == dir {
				entries[name] = workspaceEntry{Path: file, Basis: "tsconfig_paths"}
			}
		}
		if _, ok := paths[pkg.Name]; ok {
			continue
		}
		exp := pkg.Exports
		if obj, ok := exp.(map[string]any); ok {
			exp = obj["."]
		}
		file, ok := exp.(string)
		if !ok || !strings.HasPrefix(file, "./") || !fs.ValidPath(file[2:]) {
			continue
		}
		target := path.Join(dir, file)
		if owners[target] == dir {
			entries[pkg.Name] = workspaceEntry{Path: target, Basis: "workspace_manifest"}
		}
	}
	return owners, entries, nil
}

func workspaceResolution(entries map[string]workspaceEntry, facts []cg.Facts) []cg.ImportResolution {
	var rc []cg.ImportResolution
	for _, f := range facts {
		for _, imp := range f.Imports {
			if target, ok := entries[imp.Path]; ok && !imp.Dynamic {
				rc = append(rc, cg.ImportResolution{Document: f.Path, Import: imp, Targets: []string{target.Path}, Confidence: cg.Exact, Basis: target.Basis})
			}
		}
	}
	return rc
}

// Rebind the same admitted documents, including any local extraction failures.
func observeWorkspace(ctx context.Context, b *cg.Builder, a observed, rc []cg.ImportResolution) (observed, error) {
	if err := b.SetInputs(nil, rc); err != nil {
		return observed{}, err
	}
	g, report, err := b.Build(ctx)
	if err != nil {
		return observed{}, err
	}
	result := observed{Nodes: g.Nodes(), Relations: g.Relations(), Report: report, Facts: a.Facts}
	return observeQueries(ctx, g, result)
}

func TestWorkspaceResolution(t *testing.T) {
	root := fixtureRoot(t, map[string]string{
		"profile.json":          `{"workspaces":["app","app/lib","external"]}`,
		"app/package.json":      `{"name":"app","exports":"./src.ts"}`,
		"app/lib/package.json":  `{"name":"lib","exports":{".":"./index.ts"}}`,
		"external/package.json": `{"name":"external","exports":{".":{"import":"./index.ts"}}}`,
	})
	docs := []cg.Document{{Path: "app/src.ts", Content: []byte(`import {go as run} from "lib"; export function use(){ run() }`)}, {Path: "app/lib/index.ts", Content: []byte(`export function go(){}`)}, {Path: "external/index.ts", Content: []byte(`export const x=1`)}}
	owners, entries, err := workspaceEntries(root, path.Join(root, "profile.json"), docs, nil)
	if err != nil || owners["app/lib/index.ts"] != "app/lib" || len(entries) != 2 || entries["lib"].Path != "app/lib/index.ts" {
		t.Fatal(err, owners, entries)
	}
	ctx := context.Background()
	builder, err := cg.NewBuilder("control", corpusOptions(""))
	if err != nil {
		t.Fatal(err)
	}
	a, err := observeSources(ctx, builder, docs)
	if err != nil {
		t.Fatal(err)
	}
	b, err := observeWorkspace(ctx, builder, a, workspaceResolution(entries, a.Facts))
	if err != nil {
		t.Fatal(err)
	}
	if len(crossFileRelations(a.Nodes, a.Relations)) != 0 || len(crossFileRelations(b.Nodes, b.Relations)) == 0 {
		t.Fatal("expected dependency through explicit workspace entry only")
	}
}

// +case=One shared config supplies literal source paths for the named package
// and subpaths. Only submitted files inside that workspace can be targets.
// +link=component://docs/verifier/typescript.md#输入与独立参照
func TestSharedWorkspacePaths(t *testing.T) {
	root := fixtureRoot(t, map[string]string{
		"profile.json": `{"workspaces":["app","lib"],"projects":[
			{"config":"tsconfig.json","sourceRoot":"app/src"},
			{"config":"tsconfig.json","sourceRoot":"lib/src"}]}`,
		"base.json": `{"compilerOptions":{"target":"ES2024","erasableSyntaxOnly":true,"paths":{
			"lib":["./lib/src/index.ts"],"lib/util":["./lib/src/util.ts"],
			"lib/*":["./lib/src/*"],"lib/test":["./lib/test.ts"],
			"lib/fallback":["./missing.ts","./lib/src/util.ts"],
			"lib/other":["./app/src/main.ts"]}}}`,
		"tsconfig.json":    `{"extends":"./base.json","include":["app","lib"]}`,
		"app/package.json": `{"name":"app"}`,
		"app/src/main.ts":  `import { run } from "lib"; import { add } from "lib/util"; export const result = run() + add()`,
		"lib/package.json": `{"name":"lib","exports":{".":{"import":"./dist/index.js"}}}`,
		"lib/src/index.ts": `export function run() { return 1 }`,
		"lib/src/util.ts":  `export function add() { return 2 }`,
		"lib/test.ts":      `export const ignored = 1`,
	})
	profile := path.Join(root, "profile.json")
	_, docs, meta, err := loadTypeScriptOracle(t.Context(), root, profile)
	if err != nil {
		t.Fatal(err)
	}
	_, entries, err := workspaceEntries(root, profile, docs, meta.WorkspacePaths)
	if err != nil || len(docs) != 3 || len(entries) != 2 ||
		entries["lib"] != (workspaceEntry{"lib/src/index.ts", "tsconfig_paths"}) ||
		entries["lib/util"] != (workspaceEntry{"lib/src/util.ts", "tsconfig_paths"}) {
		t.Fatalf("documents=%d entries=%v err=%v", len(docs), entries, err)
	}
}
