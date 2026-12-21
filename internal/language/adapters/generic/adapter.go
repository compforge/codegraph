package generic

import (
	"context"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/language/adapters/project"
)

type Adapter struct{}

// ExtractJSON lets the TypeScript compiler own its JSONC configuration.
func ExtractJSON(ctx context.Context, f Facts, timeout time.Duration) (Facts, error) {
	if project.Format(f.Path) == "tsconfig" {
		return project.ExtractTSConfig(ctx, f, timeout)
	}
	return adapters.FromTree(Adapter{}.Extract)(ctx, f, timeout)
}

func (Adapter) Extract(ctx context.Context, f Facts, tree *gts.Tree, entry grammars.LangEntry) (Facts, error) {
	if project.Format(f.Path) != "" {
		return (project.Adapter{}).Extract(ctx, f, tree, entry)
	}
	entry.TagsQuery = grammars.ResolveTagsQuery(entry)
	f, err := syntax.Outline(ctx, f, tree, entry)
	if err == nil {
		syntax.CaptureSignatures(&f, tree)
		f.Issues = append(f.Issues, ir.Issue{Code: "unsupported_resolution", Message: "declaration outline only; reference resolution and markers are not implemented for " + f.Language, Subject: "document", Span: ir.Span{End: len(f.Source)}})
	}
	return f, err
}
func Describe(entry grammars.LangEntry) adapters.Capability {
	if entry.Name == "json" || entry.Name == "toml" {
		return project.Describe(entry)
	}
	entry.TagsQuery = grammars.ResolveTagsQuery(entry)
	return adapters.Capability{Language: entry.Name, Declarations: syntax.DeclarationKinds(entry), Relations: []string{"declares", "contains", "encloses"}, Limitations: []string{"outline is limited to grammar tags; runtime omissions are diagnostics", "syntax/outline fallback only; reference resolution and markers are not implemented; builds report partial coverage"}}
}
