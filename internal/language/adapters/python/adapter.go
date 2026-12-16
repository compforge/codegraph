package python

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/compiler/pass"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/language/syntax"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

type Adapter struct{}

func (Adapter) Extract(ctx context.Context, f Facts, tree *gts.Tree, entry grammars.LangEntry) (Facts, error) {
	f, facts, err := (syntax.ModuleExtractor{Dialect: Dialect{}}).Extract(ctx, f, tree, entry)
	if err == nil {
		retainCapturedLocals(&f)
		f.Statements = pythonProgram(&f, tree, facts)
	}
	return f, err
}
func (Adapter) Compatible(lang string) bool { return lang == "python" }
func (Adapter) ImportConfidence(imp semantic.Import, n int) semantic.Confidence {
	if n > 1 || imp.Relative == 0 {
		return semantic.Constrained
	}
	return semantic.Exact
}
func (Adapter) ExportName(f Facts, name string) (string, bool) { return name, true }
func (Adapter) NestedImport(imp semantic.Import) bool {
	return imp.Alias == "" && strings.Contains(imp.Path, ".")
}
func Passes() pass.Set {
	rules := module.Rules{Policy: Adapter{}}
	passes := rules.BasePasses()
	passes[pass.Expressions] = rules.Expressions
	return passes
}
