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
		// Module items retain every written import. Only the bindings
		// selected by scope analysis contribute names to the module.
		for _, b := range g.Scope.Files[path].Lexical.Bindings {
			if err := ctx.Err(); err != nil {
				return err
			}
			if b.Kind != "import" || b.Scope != 0 || b.ReplacedAt != 0 {
				continue
			}
			key := semantic.ExportKey{Path: path, Name: b.Name}
			if err := g.AddExport(semantic.ExportRule{Key: key, Item: b.Item.Ref(path)}, limit); err != nil {
				return err
			}
			if err := rules.ForwardExport(g, key, b.Item, false, limit); err != nil {
				return err
			}
		}
	}
	return nil
}
