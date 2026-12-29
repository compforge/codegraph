package tsprogram

import (
	"context"
	"slices"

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

// +spec=An unknown store prevents projecting a value. A nested read
// can still name a field when the slot's declared type and the checker
// at the read agree after removing nullish alternatives.
// +link=component://docs/frontend/typescript.md#局部值的来源
func nestedFieldDeclaration(c *checker.Checker, recv *ast.Node, name string) (pkg.ReceiverType, bool) {
	base, key := MemberOperand(recv)
	if base == nil || !ast.IsIdentifier(base) || conflictingReceiver(c, recv) {
		return pkg.ReceiverType{}, false
	}
	owner := c.GetSymbolAtLocation(base)
	if owner == nil {
		return pkg.ReceiverType{}, false
	}
	t := c.GetNonNullableType(c.GetTypeOfSymbol(owner))
	slot := c.GetPropertyOfType(t, key.Text())
	var declared *checker.Type
	if indexedRead(c, t, key, slot) {
		declared = c.GetStringIndexType(t)
	} else if slot != nil {
		roots := c.GetRootSymbols(slot)
		if len(roots) == 1 && declaredField(roots[0]) {
			declared = c.GetTypeOfPropertyOfType(t, key.Text())
		}
	}
	actual := c.GetTypeAtLocation(recv)
	if declared == nil || c.IsNullableType(actual) && !ast.IsOptionalChainRoot(recv.Parent) {
		return pkg.ReceiverType{}, false
	}
	actual = c.GetNonNullableType(actual)
	if actual != c.GetNonNullableType(declared) || actual.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 {
		return pkg.ReceiverType{}, false
	}
	field := c.GetPropertyOfType(actual, name)
	if !declaredField(field) {
		return pkg.ReceiverType{}, false
	}
	return sourceMemberDeclaration(c, actual, recv, field.Declarations()[0])
}

// A conditional write can leave the original slot in the reaching set.
// Check each replacement against that same non-null type. The slot itself
// may have changed, so validate the owner separately from these stores.
func (b flowChecks) declaredSlot(ctx context.Context, c *checker.Checker, recv *ast.Node, inputs []Projection, positions map[pkg.Location]*ast.Node) (bool, error) {
	if len(inputs) == 0 {
		return b.acceptsFlow(ctx, c, recv, true)
	}
	original := false
	t := c.GetNonNullableType(c.GetTypeAtLocation(recv))
	for _, input := range inputs {
		if err := b.charge(); err != nil {
			return false, err
		}
		operand := positions[input.Operand]
		if operand == nil || input != (Projection{Operand: input.Operand}) {
			return false, nil
		}
		if operand == recv {
			original = true
			continue
		}
		if conflictingReceiver(c, operand) || c.GetNonNullableType(c.GetTypeAtLocation(operand)) != t {
			return false, nil
		}
		if ok, err := b.acceptsFlow(ctx, c, operand, false); err != nil || !ok {
			return false, err
		}
	}
	if !original {
		return false, nil
	}
	return b.acceptsFlow(ctx, c, recv.Expression(), true)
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

// +spec=A single origin identifies the declaration. The access role determines
// whether that declaration can support the use.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func optionalDeclaration(property *ast.Symbol, roots []*ast.Symbol) *ast.Node {
	if len(roots) != 1 || len(roots[0].Declarations()) != 1 {
		return nil
	}
	d := roots[0].Declarations()[0]
	if !optionalPropertyOrigin(property, d) {
		return nil
	}
	return d
}

// +spec=Simple and logical assignments store the right operand unchanged
// when they write. Arithmetic updates need a separate result type.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func assignedValue(c *checker.Checker, property *ast.Symbol, access *ast.Node) *checker.Type {
	expr := access.Parent
	if ast.IsOptionalChain(access) || !ast.IsAssignmentExpression(expr, false) || c.IsReadonlySymbol(property) {
		return nil
	}
	binary := expr.AsBinaryExpression()
	if binary.Left != access || binary.OperatorToken.Kind != ast.KindEqualsToken && !ast.IsLogicalOrCoalescingAssignmentOperator(binary.OperatorToken.Kind) {
		return nil
	}
	return c.GetTypeAtLocation(binary.Right)
}

// +spec=An unresolved type can leave the writable field unambiguous.
// Recovery establishes no value or dispatch evidence. Explicit any and
// unknown still fail the write check, as do known incompatible operands.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func supportsFieldWrite(c *checker.Checker, receiver *checker.Type, property, root *ast.Symbol, assigned *checker.Type) bool {
	method := len(root.Declarations()) == 1 && ast.IsMethodSignatureDeclaration(root.Declarations()[0]) && ast.HasQuestionToken(root.Declarations()[0])
	if receiver.IsUnion() || (!declaredField(root) && !method) || c.IsReadonlySymbol(root) {
		return false
	}
	field := c.GetTypeOfPropertyOfType(receiver, property.Name())
	recovered := false
	for _, t := range []*checker.Type{field, assigned} {
		if recoveredType(c, t) {
			recovered = true
		} else if t == nil || t.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 {
			return false
		}
	}
	if recovered {
		return !method
	}
	return c.IsTypeAssignableTo(assigned, field)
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
	if !optional && len(roots) < 2 {
		return nil, nil
	}
	var assigned *checker.Type
	if writing {
		assigned = assignedValue(c, property, name.Parent)
		if assigned == nil {
			return nil, nil
		}
	}
	if optional {
		if d := optionalDeclaration(property, roots); d != nil {
			if writing && !supportsFieldWrite(c, t, property, roots[0], assigned) {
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
			return []pkg.ReceiverType{proof}, nil
		}
		if writing || !t.IsUnion() {
			return nil, nil
		}
	}
	if assigned != nil && assigned.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 {
		return nil, nil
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
	widened := optional && !declaredUnion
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
		if len(root.Declarations()) != 1 || !declaredUnion && root.Flags()&ast.SymbolFlagsOptional != 0 {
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

// +spec=A local can receive the same union from several stores. Only
// the checker selects the variant. A field proof supplies no dispatch.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func (b flowChecks) narrowedField(ctx context.Context, c *checker.Checker, site pkg.MemberSite, recv *ast.Node, inputs []Projection, positions map[pkg.Location]*ast.Node) (pkg.ReceiverType, bool, error) {
	use := b.PropertyUses[site]
	if len(inputs) == 0 || !ast.IsAccessExpression(recv.Parent) || use != pkg.Reads && use != pkg.Writes && use != ir.ReadWriteUse {
		return pkg.ReceiverType{}, false, nil
	}
	local := c.GetSymbolAtLocation(recv)
	if local == nil || conflictingReceiver(c, recv) {
		return pkg.ReceiverType{}, false, nil
	}
	union := c.GetNonNullableType(c.GetTypeOfSymbol(local))
	actual := c.GetTypeAtLocation(recv)
	if !union.IsUnion() || !slices.Contains(union.Types(), actual) {
		return pkg.ReceiverType{}, false, nil
	}
	g := guardedRead{c: c, read: recv, declared: union}
	if !g.uniqueField(site.Name) {
		return pkg.ReceiverType{}, false, nil
	}
	if ok, err := g.completeAlternatives(ctx, b, nil); err != nil || !ok {
		return pkg.ReceiverType{}, false, err
	}
	if ok, err := b.acceptsFlow(ctx, c, recv, use == pkg.Reads); err != nil || !ok {
		return pkg.ReceiverType{}, false, err
	}
	for _, input := range inputs {
		if err := b.charge(); err != nil {
			return pkg.ReceiverType{}, false, err
		}
		value := positions[input.Operand]
		if value == nil || input != (Projection{Operand: input.Operand}) || conflictingReceiver(c, value) || c.GetNonNullableType(c.GetTypeAtLocation(value)) != union {
			return pkg.ReceiverType{}, false, nil
		}
		if ok, err := b.acceptsFlow(ctx, c, value, false); err != nil || !ok {
			return pkg.ReceiverType{}, false, err
		}
	}
	field := c.GetPropertyOfType(actual, site.Name)
	if use != pkg.Reads {
		access := recv.Parent
		assigned := assignedValue(c, field, access)
		if assigned == nil && use == ir.ReadWriteUse && !ast.IsOptionalChain(access) && ast.IsAssignmentExpression(access.Parent, false) {
			// For compound updates the expression result, not the right
			// operand, is the type stored in the selected field.
			expr := access.Parent.AsBinaryExpression()
			if expr.Left == access && ast.IsCompoundAssignment(expr.OperatorToken.Kind) {
				assigned = c.GetTypeAtLocation(access.Parent)
			}
		}
		if assigned == nil || !supportsFieldWrite(c, actual, field, field, assigned) {
			return pkg.ReceiverType{}, false, nil
		}
	}
	proof, ok := sourceMemberDeclaration(c, actual, recv, field.Declarations()[0])
	return proof, ok, nil
}
