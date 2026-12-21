package python

import (
	"context"
	"strings"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/pass"
)

type Adapter struct{}

// Extract gets lexical classifications from the compiler. The syntax
// projection also supplies precise token ranges, comments and control flow.
func Extract(ctx context.Context, f Facts, timeout time.Duration) (Facts, error) {
	if err := ctx.Err(); err != nil {
		return f, err
	}
	if timeout <= 0 {
		return f, context.DeadlineExceeded
	}
	start := time.Now()
	blocks := compileScopes(f)
	if err := ctx.Err(); err != nil {
		return f, err
	}
	if timeout -= time.Since(start); timeout <= 0 {
		return f, context.DeadlineExceeded
	}
	dialect := &Dialect{blocks: blocks}
	return adapters.FromTree(dialect.extract)(ctx, f, timeout)
}

func (dialect *Dialect) extract(ctx context.Context, f Facts, tree *gts.Tree, entry grammars.LangEntry) (Facts, error) {
	f, facts, err := (syntax.ModuleExtractor{Dialect: dialect, AdditionalFacts: canopy.FactImports}).Extract(ctx, f, tree, entry)
	if err == nil {
		retainCapturedLocals(&f)
		dialect.bindNamedValues(&f)
		f.Statements = pythonProgram(&f, tree, facts)
		f.StructuredFlow = extractFlow(&f)
	}
	return f, err
}
func (Adapter) Compatible(lang string) bool { return lang == "python" }
func (Adapter) ImportConfidence(imp ir.Import, n int) ir.Confidence {
	if n > 1 || imp.Relative == 0 {
		return ir.Constrained
	}
	return ir.Exact
}
func (Adapter) NestedImport(imp ir.Import) bool {
	return imp.Alias == "" && strings.Contains(imp.Path, ".")
}
func Passes() pass.Set {
	rules := module.Rules{Policy: Adapter{}}
	passes := rules.BasePasses()
	passes[pass.ControlFlow] = flow.Lower
	passes[pass.ReachingDefinitions] = flow.FindReachingDefinitions
	passes[pass.Exports] = exports
	passes[pass.GuardOperands] = rules.GuardOperands
	passes[pass.FlowConditions] = flow.FindConditions
	passes[pass.TypeNarrowing] = types.NarrowReceivers
	passes[pass.Inference] = rules.Inference
	return passes
}
