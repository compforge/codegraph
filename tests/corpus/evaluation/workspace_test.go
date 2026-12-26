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

// +spec=Only unconditional root exports of named source workspaces supply module targets. Compiler-bound symbols never enter the graph.
func workspaceEntries(root, profile string, docs []cg.Document) (map[string]string, map[string]string, error) {
	var config struct{ Workspaces []string }
	data, err := os.ReadFile(profile)
	if err != nil {
		return nil, nil, err
	}
	if err = json.Unmarshal(data, &config); err != nil {
		return nil, nil, err
	}
	owners := map[string]string{}
	entries := map[string]string{}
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
		exp := pkg.Exports
		if obj, ok := exp.(map[string]any); ok {
			exp = obj["."]
		}
		file, ok := exp.(string)
		if !ok || !strings.HasPrefix(file, "./") || !fs.ValidPath(file[2:]) {
			continue
		}
		target := path.Join(dir, file)
		if pkg.Name != "" && owners[target] == dir {
			if _, exists := entries[pkg.Name]; exists {
				return nil, nil, fmt.Errorf("duplicate workspace package %q", pkg.Name)
			}
			entries[pkg.Name] = target
		}
	}
	return owners, entries, nil
}

func workspaceResolution(entries map[string]string, facts []cg.Facts) cg.ResolutionContext {
	var rc cg.ResolutionContext
	for _, f := range facts {
		for _, imp := range f.Imports {
			if target := entries[imp.Path]; target != "" && !imp.Dynamic {
				rc.Imports = append(rc.Imports, cg.ImportResolution{Document: f.Path, Import: imp, Targets: []string{target}, Confidence: cg.Exact, Basis: "workspace_manifest"})
			}
		}
	}
	return rc
}

// Rebind the same admitted documents, including any local extraction failures.
func observeWorkspace(ctx context.Context, b *cg.Builder, a observed, rc cg.ResolutionContext) (observed, error) {
	if err := b.SetResolutionContext(rc); err != nil {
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
	owners, entries, err := workspaceEntries(root, path.Join(root, "profile.json"), docs)
	if err != nil || owners["app/lib/index.ts"] != "app/lib" || len(entries) != 2 || entries["lib"] != "app/lib/index.ts" {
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
