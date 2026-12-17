package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

// exports binds ECMAScript export items in the defining module.
// An imported local can be re-exported under another public name.
func exports(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	rules := module.Rules{Policy: Adapter{}}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		scope := g.Index.Namespace(g.Index.Roots[path])
		items := g.Index.ModuleItems[path]
		imports := map[string][]semantic.ImportSite{}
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
			key := semantic.ExportKey{Path: path, Name: b.ExportedName}
			if key.Name != "" {
				if err := g.AddExport(semantic.ExportRule{Key: key, Item: item.Ref}, limit); err != nil {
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
				if !ref.IsDeclaration() || g.Index.Entities[ref].Kind == pkg.Property {
					continue
				}
				// Only an explicit export of this expression can publish a literal.
				decl := g.Index.Files[path].Declarations[ref.Declaration]
				if _, literal := decl.Extension.(functionLiteral); literal && decl.NameSpan != item.NameSpan {
					continue
				}
				entity := g.Index.Entities[ref]
				space := semantic.ValueSpace
				if entity.Kind == pkg.Interface || entity.Kind == pkg.TypeAlias {
					space = semantic.TypeSpace
				} else if entity.IsType() {
					space |= semantic.TypeSpace
				}
				if err := g.AddExport(semantic.ExportRule{Key: key, Declaration: ref, Space: space, TypeOnly: b.TypeOnly}, limit); err != nil {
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
