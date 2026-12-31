package golang

import (
	"context"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

func bindImports(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
	x := g.Index
	packages := map[string][]Ref{}
	// A directory can contain other languages, tests and multiple packages.
	// Resolve each imported directory once, in snapshot order.
	packageRoots := func(dir string) []Ref {
		if roots, ok := packages[dir]; ok {
			return roots
		}
		var roots []Ref
		for _, p := range slices.Sorted(g.Scope.DocumentsIn(dir)) {
			if x.Files[p].Language != "go" || strings.HasSuffix(p, "_test.go") {
				continue
			}
			if root, ok := x.Roots[p]; ok && !slices.Contains(roots, root) {
				roots = append(roots, root)
			}
		}
		packages[dir] = roots
		return roots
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
				targets = packageRoots(dir)
				links = x.GitlinkPaths([]string{dir})
			}
			if x.ResolvePackage(f, i, len(targets)+len(links)) != ir.ModuleResolved {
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
				key := ir.EdgeKey{Source: ir.DocumentRef(name), Target: target, Kind: "imports", Path: name, Span: imp.Span}
				proof := ir.Evidence{Confidence: confidence, Basis: basis}
				x.AddEvidence(key, proof)
				key.Source = item
				x.AddEvidence(key, proof)
				if entity.Binding.Form == ir.FormNamespace && !target.IsDocument() {
					key.Kind = "aliases"
					x.AddEvidence(key, proof)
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
