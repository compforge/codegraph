package ecmascript

import (
	"context"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/pass"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
)

type Adapter struct{}

func (Adapter) Extract(ctx context.Context, f Facts, tree *gts.Tree, entry grammars.LangEntry) (Facts, error) {
	dialect := &Dialect{}
	f, extracted, err := (syntax.ModuleExtractor{Dialect: dialect}).Extract(ctx, f, tree, entry)
	if err == nil {
		dialect.bindDynamicImports(&f, tree.Language())
		bindNamespaceUses(&f, tree)
		groupInterfaces(&f)
		extractValues(&f, tree, extracted)
		if f.Language == "typescript" || f.Language == "tsx" {
			f.StructuredFlow = extractFlow(&f, tree)
		}
		err = extractInvocations(ctx, &f, tree, extracted)
	}
	return f, err
}
func (Adapter) Compatible(lang string) bool {
	return lang == "javascript" || lang == "typescript" || lang == "tsx"
}
func (Adapter) ImportConfidence(imp ir.Import, n int) ir.Confidence {
	if n > 1 {
		return ir.Constrained
	}
	return ir.Exact
}
func (Adapter) NestedImport(imp ir.Import) bool { return false }
func Passes(language string) pass.Set {
	rules := module.Rules{Policy: Adapter{}, Library: Environment().Library}
	passes := rules.BasePasses()
	passes[pass.Exports] = exports
	if language == "typescript" || language == "tsx" {
		passes[pass.ControlFlow] = flow.Lower
		passes[pass.ReachingDefinitions] = flow.FindReachingDefinitions
		passes[pass.MemberFlow] = flow.FindMemberFlow
		passes[pass.GuardOperands] = rules.GuardOperands
		passes[pass.FlowConditions] = flow.FindConditions
		passes[pass.TypeNarrowing] = types.NarrowReceivers
		passes[pass.Contracts] = methodRelations
		passes[pass.Signatures] = rules.Signatures
		passes[pass.Inference] = rules.Inference
		passes[pass.Arguments] = flow.BindArguments
		passes[pass.Dispatch] = module.Dispatch
		passes[pass.MemberEvidence] = receiverEvidence(rules)
	}
	return passes
}

// TS and TSX share one checker program. The language unit owning the
// project's first file requests evidence before binding references.
func receiverEvidence(rules module.Rules) pass.Func {
	return func(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
		provider := g.Scope.Resolution.TypeScriptProvider
		if provider == nil {
			provider = tsgo.New(tsgo.Project{})
		}
		var project []string
		for _, path := range g.Scope.Names {
			switch g.Scope.Files[path].Language {
			case "typescript", "tsx":
				if len(project) == 0 && path != paths[0] {
					return nil
				}
				project = append(project, path)
			}
		}
		return rules.ReceiverEvidence(ctx, g, project, limit, provider)
	}
}
