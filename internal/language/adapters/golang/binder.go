package golang

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

func Passes() analysis.Passes {
	return analysis.Passes{
		analysis.Imports:    bindImports,
		analysis.Receivers:  bindReceivers,
		analysis.Heritage:   bindHeritage,
		analysis.Contracts:  contracts,
		analysis.References: references,
		analysis.Calls:      calls,
		analysis.Arguments:  arguments,
		analysis.Dispatch:   dispatch,
	}
}

func bindHeritage(ctx context.Context, g *analysis.SemanticGraph, paths []string, limit int) error {
	return g.RecordRelations(resolveTypeRelations(ctx, g.Scope.Files, paths, &NamespaceIndex{Index: g.Index}, limit))
}

func bindReceivers(ctx context.Context, g *analysis.SemanticGraph, paths []string, _ int) error {
	index := g.Index
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := index.Files[name]
		for i, d := range f.Declarations {
			if d.Receiver == "" {
				continue
			}
			var targets []Ref
			for _, target := range index.Namespace(index.Roots[name]).Members(d.Receiver) {
				if !target.IsDeclaration() {
					continue
				}
				switch index.Files[target.Path].Declarations[target.Declaration].Kind {
				case "struct", "interface", "type", "type_alias":
				default:
					continue
				}
				if strings.HasSuffix(target.Path, "_test.go") && !strings.HasSuffix(name, "_test.go") {
					continue
				}
				targets = append(targets, target)
			}
			confidence := analysis.Exact
			if len(targets) == 0 {
				g.Gaps = append(g.Gaps, Gap{Path: name, Code: "unresolved_receiver", Reference: d.Receiver, Relation: "contains", Span: d.Span})
			} else if len(targets) > 1 {
				confidence = analysis.Constrained
			}
			for _, owner := range targets {
				index.Add(Edge{Source: owner, Target: analysis.SourceRef(name, i), Kind: "contains", Confidence: confidence, Basis: "receiver_declaration", Path: name, Span: d.Span})
				if err := index.Err(); err != nil {
					return err
				}
			}
		}

	}
	return nil
}

func bindImports(ctx context.Context, g *analysis.SemanticGraph, paths []string, _ int) error {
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
			item := analysis.ImportItemRef(name, i, -1)
			entity := x.Entities[item]
			if imp.Alias == "" && len(targets) == 1 {
				binding := *entity.Binding
				binding.LocalName = x.Entities[targets[0]].Name
				entity.Name, entity.Binding = binding.LocalName, &binding
				x.Entities[item] = entity
			}
			// The document and source occurrence share a single resolution.
			add := func(target Ref, basis string, confidence analysis.Confidence) error {
				edge := Edge{Source: analysis.DocumentRef(name), Target: target, Kind: "imports", Confidence: confidence, Basis: basis, Path: name, Span: imp.Span}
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
				if err := add(analysis.DocumentRef(link), "gitlink_boundary", analysis.Exact); err != nil {
					return err
				}
			}
			confidence := analysis.Exact
			if len(targets) > 1 {
				confidence = analysis.Constrained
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
