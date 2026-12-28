package tsprogram

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func declaredField(field *ast.Symbol) bool {
	if field == nil || field.CheckFlags()&(ast.CheckFlagsPartial|ast.CheckFlagsMapped|ast.CheckFlagsSynthetic) != 0 || len(field.Declarations()) != 1 {
		return false
	}
	d := field.Declarations()[0]
	return ast.IsPropertySignatureDeclaration(d) || ast.IsPropertyDeclaration(d)
}

// +spec=A mapped property can become optional even when its source was
// required. The checker retains a synthetic origin across key remapping,
// so require the mapped symbol itself to link to the same declaration.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func optionalPropertyOrigin(property *ast.Symbol, d *ast.Node) bool {
	if property.CheckFlags()&ast.CheckFlagsSynthetic != 0 ||
		!(ast.IsPropertySignatureDeclaration(d) || ast.IsPropertyDeclaration(d) || ast.IsMethodSignatureDeclaration(d)) {
		return false
	}
	if property.CheckFlags()&ast.CheckFlagsMapped == 0 {
		return ast.HasQuestionToken(d)
	}
	return len(property.Declarations()) == 1 && property.Declarations()[0] == d
}

// +spec=A field or method signature proves a read, never presence or dispatch.
// Apply the same declaration check to a direct read and to each reaching value.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func optionalReadDeclaration(property *ast.Symbol, roots []*ast.Symbol) *ast.Node {
	if len(roots) != 1 || len(roots[0].Declarations()) != 1 {
		return nil
	}
	d := roots[0].Declarations()[0]
	if !optionalPropertyOrigin(property, d) {
		return nil
	}
	return d
}

// +spec=An ordinary field use may refer to several declarations. Every
// alternative must support the use. These are property origins only and
// never supply runtime call targets.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func (b *Batch) propertyOrigins(ctx context.Context, c *checker.Checker, origins receiverOrigins, site pkg.MemberSite, recv, name *ast.Node) ([]pkg.ReceiverType, error) {
	use := b.PropertyUses[site]
	// +spec=Looking up a callee reads the declaration even if the function
	// value is optional. This proof belongs only to the reference binding.
	// +link=component://docs/frontend/typescript.md#被调用成员的声明
	reading := use == pkg.Reads || use == ir.CallTargetUse
	writing := use == pkg.Writes || use == ir.ReadWriteUse
	if !reading && !writing {
		return nil, nil
	}
	if !(ast.IsAccessExpression(name.Parent) || ast.IsBindingElement(name.Parent)) || conflictingReceiver(c, recv) {
		return nil, nil
	}
	// A defaulted binding may come from the initializer instead of the
	// projected member. A union of both shapes cannot prove either origin.
	if ast.IsIdentifier(recv) {
		d := uniqueValueDeclaration(c.GetSymbolAtLocation(recv))
		for d != nil && ast.IsBindingElement(d) {
			if d.Initializer() != nil {
				return nil, nil
			}
			d = d.Parent.Parent
		}
	}
	t := readType(c, recv)
	if t == nil || c.IsNullableType(t) && !ast.IsOptionalChain(name.Parent) {
		return nil, nil
	}
	t = c.GetNonNullableType(t)
	if t.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 {
		return nil, nil
	}
	// +spec=Resolve #field in its lexical class. The public key "#field"
	// may refer to an entirely different declaration on the same object.
	// +link=component://docs/frontend/typescript.md#联合与交叉类型
	var property *ast.Symbol
	if ast.IsPrivateIdentifier(name) {
		property = c.GetPrivateIdentifierPropertyOfType(t, site.Name, name)
	} else {
		property = c.GetPropertyOfType(t, site.Name)
	}
	if property == nil || property.CheckFlags()&ast.CheckFlagsPartial != 0 {
		return nil, nil
	}
	roots := c.GetRootSymbols(property)
	optional := property.Flags()&ast.SymbolFlagsOptional != 0
	if reading && optional {
		if d := optionalReadDeclaration(property, roots); d != nil {
			proof, ok := sourceMemberDeclaration(c, t, recv, d)
			if !ok {
				return nil, nil
			}
			proof, ok = origins.factoryProof(ctx, c, recv, proof)
			if !ok {
				return nil, nil
			}
			return []pkg.ReceiverType{proof}, nil
		}
	}
	// +spec=An optional assignment needs one explicit field. The write
	// checks below also require a writable target and an assignable value.
	// +link=component://docs/frontend/typescript.md#联合与交叉类型
	optionalWrite := optional && writing
	if optionalWrite {
		if t.IsUnion() || len(roots) != 1 || !declaredField(property) ||
			!ast.HasQuestionToken(property.Declarations()[0]) || ast.IsOptionalChain(name.Parent) {
			return nil, nil
		}
	} else if optional {
		if !t.IsUnion() {
			return nil, nil
		}
	} else if len(roots) < 2 {
		return nil, nil
	}
	var assigned *checker.Type
	if writing {
		expr := name.Parent.Parent
		if !ast.IsAssignmentExpression(expr, false) || expr.AsBinaryExpression().Left != name.Parent || c.IsReadonlySymbol(property) {
			return nil, nil
		}
		// +spec=The write branch of ??= stores the right operand unchanged.
		// Arithmetic updates require a separate result type check.
		// +link=component://docs/frontend/typescript.md#联合与交叉类型
		op := expr.AsBinaryExpression().OperatorToken.Kind
		if op != ast.KindEqualsToken && op != ast.KindQuestionQuestionEqualsToken {
			return nil, nil
		}
		assigned = c.GetTypeAtLocation(expr.AsBinaryExpression().Right)
		if assigned.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 {
			return nil, nil
		}
	}
	// +spec=An optional union read needs a declared field on every branch.
	// Flattened roots alone can omit a branch with no source declaration.
	// +link=component://docs/frontend/typescript.md#联合与交叉类型
	declaredUnion := optional && len(roots) > 1
	for _, alt := range t.Distributed() {
		if err := b.charge(); err != nil {
			return nil, err
		}
		if declaredUnion {
			declaredUnion = declaredField(c.GetPropertyOfType(alt, property.Name()))
		}
		value := c.GetTypeOfPropertyOfType(alt, property.Name())
		if value == nil || value.Flags()&checker.TypeFlagsAnyOrUnknown != 0 || assigned != nil && !c.IsTypeAssignableTo(assigned, value) {
			return nil, nil
		}
		for _, part := range value.Distributed() {
			if err := b.charge(); err != nil {
				return nil, err
			}
			if part.Flags()&checker.TypeFlagsInstantiable != 0 || len(c.GetCallSignatures(part)) != 0 || len(c.GetConstructSignatures(part)) != 0 {
				return nil, nil
			}
		}
	}
	// The checker widens {item: value} | {} with a synthetic optional
	// item: undefined. Keep only real keys of a guarded read.
	declaredOptional := optionalWrite || declaredUnion
	widened := optional && !declaredOptional
	if widened {
		next := name.Parent.Parent
		if !ast.IsAccessExpression(next) || next.Expression() != name.Parent || !ast.IsOptionalChainRoot(next) {
			return nil, nil
		}
	}
	var proofs []pkg.ReceiverType
	seen := map[pkg.Location]bool{}
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := b.charge(); err != nil {
			return nil, err
		}
		if len(root.Declarations()) != 1 || !declaredOptional && root.Flags()&ast.SymbolFlagsOptional != 0 {
			return nil, nil
		}
		d := root.Declarations()[0]
		if widened && !ast.IsPropertyAssignment(d) && !ast.IsShorthandPropertyAssignment(d) {
			return nil, nil
		}
		switch d.Kind {
		case ast.KindPropertySignature, ast.KindPropertyDeclaration, ast.KindPropertyAssignment, ast.KindShorthandPropertyAssignment:
		default:
			return nil, nil
		}
		if assigned != nil && c.IsReadonlySymbol(root) {
			return nil, nil
		}
		proof, ok := sourceMemberDeclaration(c, t, recv, d)
		if !ok {
			return nil, nil
		}
		proof, ok = origins.factoryProof(ctx, c, recv, proof)
		if !ok {
			return nil, nil
		}
		if !seen[proof.Member] {
			seen[proof.Member] = true
			proofs = append(proofs, proof)
		}
	}
	return proofs, nil
}
