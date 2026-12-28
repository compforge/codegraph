package tsprogram

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=A later insertion can widen a collection without changing an
// earlier read. Retain only the input sites that reach this subscript.
// +link=component://docs/compiler/analysis.md#数组元素类型
func (b *Batch) arrayLoad(ctx context.Context, c *checker.Checker, site pkg.MemberSite, read *ast.Node, positions map[pkg.Location]*ast.Node) error {
	inputs := b.Projections[site]
	if b.Expressions == nil || len(inputs) == 0 || !inputs[0].ArrayElement {
		return nil
	}
	read = ast.SkipParentheses(read)
	if !ast.IsElementAccessExpression(read) || !ast.IsIdentifier(read.Expression()) {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	key := expressionKey(site.Path, read.Expression(), ir.ExpressionType)
	unknown := false
	var sources []ir.ExpressionKey
	for _, input := range inputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		value := positions[input.Operand]
		if !input.ArrayElement || value == nil || input.Operand.Path != site.Path {
			return nil
		}
		if len(b.Evidence[site].Operands) == 0 {
			// Failed member selection alone cannot prove an unknown element.
			if err := b.charge(); err != nil {
				return err
			}
			if !arrayInput(c, read, value, input.Spread) {
				return nil
			}
			if c.GetTypeAtLocation(value).Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
				unknown = true
			}
		}
		sources = append(sources, expressionKey(site.Path, value, ir.ExpressionType))
	}
	if len(b.Evidence[site].Operands) == 0 && !unknown {
		return nil
	}
	if b.Arrays == nil {
		b.Arrays = map[pkg.MemberSite]CheckedValue{}
	}
	v := CheckedValue{Key: key, Inputs: sources}
	if unknown {
		v.Intrinsic = ir.Unknown
	}
	b.Arrays[site] = v
	return nil
}
