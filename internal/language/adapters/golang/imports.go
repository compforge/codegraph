package golang

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/semantic"
)

func bindImports(ctx context.Context, g *semantic.Graph, paths []string, _ int) error {
	x := g.Index
	packages := map[string][]Ref{}
	seen := map[Ref]bool{}
	for _, p := range paths {
		root, ok := x.Roots[p]
		if !ok || seen[root] || strings.HasSuffix(p, "_test.go") {
			continue
		}
		seen[root] = true
		dir := path.Dir(p)
		packages[dir] = append(packages[dir], root)
	}
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := x.Files[name]
		for i, imp := range f.Imports {
			if f.External != nil && f.External.Import(i) {
				continue
			}
			var targets []Ref
			var links []string
			if dir, ok := x.Resolution.GoImportDir(imp.Path); ok {
				targets = packages[dir]
				links = x.GitlinkPaths([]string{dir})
			}
			if len(targets)+len(links) == 0 {
				g.Gaps = append(g.Gaps, Gap{Path: name, Code: "unresolved_import", Reference: imp.Path, Relation: "imports", Span: imp.Span})
				continue
			}
			item := semantic.ImportItemRef(name, i, -1)
			entity := x.Entities[item]
			if imp.Alias == "" && len(targets) == 1 {
				binding := *entity.Binding
				binding.LocalName = x.Entities[targets[0]].Name
				entity.Name, entity.Binding = binding.LocalName, &binding
				x.Entities[item] = entity
			}
			// The document and source occurrence share a single resolution.
			add := func(target Ref, basis string, confidence semantic.Confidence) error {
				edge := Edge{Source: semantic.DocumentRef(name), Target: target, Kind: "imports", Confidence: confidence, Basis: basis, Path: name, Span: imp.Span}
				x.Add(edge)
				edge.Source = item
				x.Add(edge)
				if entity.Binding.Form == "namespace" && !target.IsDocument() {
					edge.Kind = "aliases"
					x.Add(edge)
				}
				return x.Err()
			}
			for _, link := range links {
				if err := add(semantic.DocumentRef(link), "gitlink_boundary", semantic.Exact); err != nil {
					return err
				}
			}
			confidence := semantic.Exact
			if len(targets) > 1 {
				confidence = semantic.Constrained
			}
			for _, target := range targets {
				if err := add(target, "package_import", confidence); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
