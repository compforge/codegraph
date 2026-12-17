package python

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/semantic"
)

// exports exposes Python module-scope declarations and imports.
// Imports local to a function cannot be reached through the module.
func exports(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	rules := module.Rules{Policy: Adapter{}}
	for _, path := range paths {
		reaching := g.Index.Reaching[path]
		if reaching.NoNormalExit {
			continue
		}
		exit := reaching.Exit
		f := g.Scope.Files[path]
		for name, ref := range g.Index.Namespace(g.Index.Roots[path]).AllMembers {
			if err := ctx.Err(); err != nil {
				return err
			}
			if defs, ok := exit[name]; ok && ref.IsDeclaration() && (defs.MayBeUnbound || !slices.Contains(defs.Sites, f.Declarations[ref.Declaration].NameSpan)) {
				continue
			}
			key := semantic.ExportKey{Path: path, Name: name}
			// An annotation may reference an ordinary binding, including a TypeVar.
			if err := g.AddExport(semantic.ExportRule{Key: key, Item: ref, Declaration: ref, Space: semantic.TypeSpace | semantic.ValueSpace}, limit); err != nil {
				return err
			}
		}
		// Module items retain every written import. Only the bindings
		// reaching the normal module exit contribute names to the module.
		for _, b := range f.Lexical.Bindings {
			if err := ctx.Err(); err != nil {
				return err
			}
			if b.Kind != "import" || b.Scope != 0 {
				continue
			}
			if defs := exit[b.Name]; exit != nil && (defs.MayBeUnbound || !defs.Contains(b)) {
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
