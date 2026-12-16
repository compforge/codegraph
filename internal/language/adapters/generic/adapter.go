package generic

import (
	"context"

	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/language/adapters/project"
	"github.com/compforge/codegraph/internal/language/syntax"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

type Adapter struct{}

func (Adapter) Extract(ctx context.Context, f Facts, tree *gts.Tree, entry grammars.LangEntry) (Facts, error) {
	if project.Format(f.Path) != "" {
		return (project.Adapter{}).Extract(ctx, f, tree, entry)
	}
	entry.TagsQuery = grammars.ResolveTagsQuery(entry)
	f, err := syntax.Outline(ctx, f, tree, entry)
	if err == nil {
		syntax.CaptureSignatures(&f, tree)
		f.Issues = append(f.Issues, semantic.Issue{Code: "unsupported_resolution", Message: "declaration outline only; reference resolution and markers are not implemented for " + f.Language, Subject: "document", Span: semantic.Span{End: len(f.Source)}})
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
