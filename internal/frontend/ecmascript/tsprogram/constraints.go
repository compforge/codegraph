package tsprogram

import (
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

type CheckedSignature struct {
	Owner      pkg.Location
	Parameters []CheckedValue
	Result     CheckedValue
}

func parameter(t *checker.Type) (ir.TypeParameter, *ast.Node) {
	if t == nil || !t.IsTypeParameter() || t.Symbol() == nil || len(t.Symbol().Declarations()) != 1 {
		return ir.TypeParameter{}, nil
	}
	d := t.Symbol().Declarations()[0]
	if !ast.IsTypeParameterDeclaration(d) || !ast.IsFunctionDeclaration(d.Parent) || d.Parent.Name() == nil {
		return ir.TypeParameter{}, nil
	}
	at := sourceName(d.Parent)
	slot := slices.Index(d.Parent.TypeParameters(), d)
	if at.Path == "" || slot < 0 {
		return ir.TypeParameter{}, nil
	}
	return ir.TypeParameter{Owner: ir.SourceLocation{Path: at.Path, Span: ir.Span{Start: at.StartByte, End: at.EndByte}}, Slot: slot}, d.Parent
}

// +spec=Only a consumed type parameter demands its bound. Ask the
// checker for both the final constraint and each direct provenance edge.
// +link=component://docs/compiler/analysis.md#泛型上界与成员查找
func (b *Batch) constrainedReceiver(c *checker.Checker, t *checker.Type, expression *Expression) error {
	p, fn := parameter(t)
	if !p.Valid() {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	base := c.GetBaseConstraintOfType(t)
	if base == nil {
		return nil
	}
	seen := map[ir.TypeParameter]bool{}
	for p.Valid() && !seen[p] {
		if err := b.charge(); err != nil {
			return err
		}
		seen[p] = true
		bound := checkedValue(p.BoundKey(), base)
		t = c.GetConstraintOfTypeParameter(t)
		p, _ = parameter(t)
		if p.Valid() {
			bound.Inputs = []ir.ExpressionKey{p.BoundKey()}
		}
		expression.Inputs = append(expression.Inputs, bound)
	}
	sig := c.GetSignatureFromDeclaration(fn)
	if sig == nil || sig.HasRestParameter() || sig.ThisParameter() != nil {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	out := &CheckedSignature{Owner: sourceName(fn), Result: checkedValue(ir.ExpressionKey{}, c.GetReturnTypeOfSignature(sig))}
	for _, sym := range sig.Parameters() {
		if err := b.charge(); err != nil {
			return err
		}
		out.Parameters = append(out.Parameters, checkedValue(ir.ExpressionKey{}, c.GetTypeOfSymbol(sym)))
	}
	expression.Signatures = append(expression.Signatures, *out)
	return nil
}
