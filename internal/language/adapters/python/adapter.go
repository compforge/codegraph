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
	dialect := &Dialect{}
	f, facts, err := (syntax.ModuleExtractor{Dialect: dialect}).Extract(ctx, f, tree, entry)
	if err == nil {
		retainCapturedLocals(&f)
		dialect.bindNamedValues(&f)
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
func (Adapter) NestedImport(imp semantic.Import) bool {
	return imp.Alias == "" && strings.Contains(imp.Path, ".")
}
func Passes() pass.Set {
	rules := module.Rules{Policy: Adapter{}}
	passes := rules.BasePasses()
	passes[pass.ControlFlow] = controlFlow
	passes[pass.ReachingDefinitions] = semantic.FindReachingDefinitions
	passes[pass.Exports] = exports
	passes[pass.GuardOperands] = rules.GuardOperands
	passes[pass.TypeNarrowing] = semantic.NarrowTypes
	passes[pass.Inference] = rules.Inference
	return passes
}
