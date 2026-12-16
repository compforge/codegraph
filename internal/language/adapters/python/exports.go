package python

import (
	"context"

	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/semantic"
)

// exports exposes Python module-scope declarations and imports.
// Imports local to a function cannot be reached through the module.
func exports(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	rules := module.Rules{Policy: Adapter{}}
	for _, path := range paths {
		for name, ref := range g.Index.Namespace(g.Index.Roots[path]).AllMembers {
			if err := ctx.Err(); err != nil {
				return err
			}
			key := semantic.ExportKey{Path: path, Name: name}
			// An annotation may reference an ordinary binding, including a TypeVar.
			if err := g.AddExport(semantic.ExportRule{Key: key, Item: ref, Declaration: ref, Space: semantic.TypeSpace | semantic.ValueSpace}, limit); err != nil {
				return err
			}
		}
		for _, item := range g.Index.ModuleItems[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if item.Kind != "Import" || item.Owner >= 0 || item.Binding.LocalName == "" {
				continue
			}
			key := semantic.ExportKey{Path: path, Name: item.Binding.LocalName}
			if err := g.AddExport(semantic.ExportRule{Key: key, Item: item.Ref}, limit); err != nil {
				return err
			}
			if err := rules.ForwardExport(g, key, item, false, limit); err != nil {
				return err
			}
		}
	}
	return nil
}
