package adapters

import (
	"context"
	"fmt"
	"time"

	"github.com/compforge/codegraph/internal/ir"
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// FromTree keeps the shared gotreesitter parser and Canopy projections
// available to languages that need them. Native frontends bypass this path.
func FromTree(lower func(context.Context, ir.Facts, *gts.Tree, grammars.LangEntry) (ir.Facts, error)) Extractor {
	return func(ctx context.Context, f ir.Facts, timeout time.Duration) (ir.Facts, error) {
		entry := grammars.DetectLanguage(f.Path)
		if entry == nil {
			return f, fmt.Errorf("no grammar for %s", f.Path)
		}
		parseCtx, cancel := context.WithTimeout(ctx, timeout)
		tree, err := entry.ParseStrict(parseCtx, f.Source)
		cancel()
		if tree != nil {
			defer tree.Release()
		}
		if err != nil {
			return f, fmt.Errorf("parse %s: %w", f.Path, err)
		}
		if err := ctx.Err(); err != nil {
			return f, err
		}
		if tree == nil || tree.RootNode() == nil || tree.RootNode().HasErrorOrMissing() {
			return f, fmt.Errorf("parse %s: incomplete syntax tree", f.Path)
		}
		return lower(ctx, f, tree, *entry)
	}
}
