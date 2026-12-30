package golang

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

func bindImports(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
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
			var targets []Ref
			var links []string
			if dir, ok := x.Resolution.GoImportDir(imp.Path); ok {
				targets = packages[dir]
				links = x.GitlinkPaths([]string{dir})
			}
			switch status := x.Resolution.ModuleStatus(f, i, len(targets)+len(links)); status {
			case ir.ModuleExternal:
				continue
			case ir.ModuleDynamic, ir.ModuleMissing:
				g.Gaps = append(g.Gaps, Gap{Module: status, Path: name, Reference: imp.Path, Relation: "imports", Span: imp.Span})
				continue
			}
			item := ir.ImportItemRef(name, i, -1)
			entity := x.Nodes[item]
			if imp.Alias == "" && len(targets) == 1 {
				binding := *entity.Binding
				binding.LocalName = x.Nodes[targets[0]].Name
				entity.Name, entity.Binding = binding.LocalName, &binding
				x.Nodes[item] = entity
			}
			// The document and source occurrence share a single resolution.
			add := func(target Ref, basis string, confidence ir.Confidence) error {
				edge := Edge{Edge: ir.DocumentRef(name).To(target), RelationKind: "imports", Confidence: confidence, Basis: basis, Path: name, Span: imp.Span}
				x.Add(edge)
				edge.Source = item
				x.Add(edge)
				if entity.Binding.Form == ir.FormNamespace && !target.IsDocument() {
					edge.RelationKind = "aliases"
					x.Add(edge)
				}
				return x.Err()
			}
			for _, link := range links {
				if err := add(ir.DocumentRef(link), "gitlink_boundary", ir.Exact); err != nil {
					return err
				}
			}
			confidence := ir.Exact
			if len(targets) > 1 {
				confidence = ir.Constrained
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
