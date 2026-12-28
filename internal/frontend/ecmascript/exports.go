package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/ir"
)

// exports binds ECMAScript export items in the defining module.
// An imported local can be re-exported under another public name.
func exports(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	rules := module.Rules{Policy: Adapter{}}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		scope := g.Index.Namespace(g.Index.Roots[path])
		items := g.Index.ModuleItems[path]
		if len(items) == 0 {
			continue
		}
		// +spec=Exports preserve the SDK's lexical meanings. In particular,
		// a namespace containing only types cannot be queried as a value.
		// +link=component://docs/frontend/typescript.md#可见性与类型关系
		spaces := make(map[int]ir.BindingSpace)
		for _, local := range f.Lexical.Bindings {
			if local.Scope == 0 && local.Target >= 0 {
				spaces[local.Target] = local.Space
			}
		}
		imports := map[string][]ir.ImportSite{}
		for _, item := range items {
			if item.Owner < 0 && item.Kind == "Import" && item.Binding.LocalName != "" {
				imports[item.Binding.LocalName] = append(imports[item.Binding.LocalName], item.Site)
			}
		}
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if item.Owner >= 0 || item.Kind != "Export" {
				continue
			}
			b := item.Binding
			key := ir.ExportKey{Path: path, Name: b.ExportedName, Wildcard: b.Form == ir.FormWildcard}
			if !key.Wildcard {
				if err := g.AddExport(ir.ExportRule{Key: key, Item: item.Ref}, limit); err != nil {
					return err
				}
			}
			if item.Site.Import >= 0 {
				if err := rules.ForwardExport(g, key, item.Site, false, limit); err != nil {
					return err
				}
				continue
			}
			for _, ref := range scope.Members(b.LocalName) {
				if !ref.IsDeclaration() || ref.Path != path || g.Index.IsOverloadSignature(ref) || !module.MatchesLocalExport(f, item, ref.Declaration) {
					continue
				}
				space := spaces[ref.Declaration]
				if space == 0 {
					// A directly exported expression has no module binding.
					if item.NameSpan != f.Declarations[ref.Declaration].NameSpan {
						continue
					}
					space = ir.ValueSpace
				}
				if err := g.AddExport(ir.ExportRule{Key: key, Declaration: ref, Space: space, TypeOnly: b.TypeOnly}, limit); err != nil {
					return err
				}
			}
			for _, imp := range imports[b.LocalName] {
				if err := rules.ForwardExport(g, key, imp, b.TypeOnly, limit); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
