package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/pass"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/language/syntax"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

type Adapter struct{}

func (Adapter) Extract(ctx context.Context, f Facts, tree *gts.Tree, entry grammars.LangEntry) (Facts, error) {
	f, extracted, err := (syntax.ModuleExtractor{Dialect: &Dialect{}}).Extract(ctx, f, tree, entry)
	if err == nil {
		bindNamespaceUses(&f, tree)
		groupInterfaces(&f)
		extractValues(&f, tree, extracted)
		err = extractInvocations(ctx, &f, tree, extracted)
	}
	return f, err
}
func (Adapter) Compatible(lang string) bool {
	return lang == "javascript" || lang == "typescript" || lang == "tsx"
}
func (Adapter) ImportConfidence(imp semantic.Import, n int) semantic.Confidence {
	if n > 1 {
		return semantic.Constrained
	}
	return semantic.Exact
}
func (Adapter) ExportName(f Facts, name string) (string, bool) {
	s, ok := f.Exports[name]
	return s, ok
}
func (Adapter) NestedImport(imp semantic.Import) bool { return false }
func Passes(language string) pass.Set {
	rules := module.Rules{Policy: Adapter{}}
	passes := rules.BasePasses()
	if language == "typescript" || language == "tsx" {
		passes[pass.Contracts] = methodRelations
		passes[pass.Signatures] = rules.Signatures
		passes[pass.Expressions] = rules.Expressions
	}
	return passes
}
