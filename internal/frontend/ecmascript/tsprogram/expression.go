package tsprogram

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Expression records a receiver and its direct inputs. The program owns
// compiler types, only source identities and primitive types cross this boundary.
type Expression struct {
	Fields     []pkg.Location // property names paired with the surviving value inputs
	Signatures []CheckedSignature
	Value      CheckedValue
	Inputs     []CheckedValue
}

// A later receiver can be the first one admitted to the graph. Replay
// the signatures supplying its type queries together with the value inputs.
type declarationInputs struct {
	values     []CheckedValue
	signatures []CheckedSignature
}

type CheckedValue struct {
	ReturnQuery    bool
	MayBeUndefined bool
	Operands       []ir.Type
	TupleView      *ir.TupleView
	Library        string
	Nullable       bool
	Application    ir.SourceLocation
	Layers         []ir.TypeLayer
	Parameter      ir.TypeParameter
	Key            ir.ExpressionKey
	Declaration    pkg.Location
	Intrinsic      ir.IntrinsicType
	Inputs         []ir.ExpressionKey
}

func checkedValue(key ir.ExpressionKey, t *checker.Type) CheckedValue {
	v := CheckedValue{Key: key}
	if t == nil {
		return v
	}
	switch {
	case t.IsTypeParameter():
		v.Parameter, _ = parameter(t)
	case t.Flags()&checker.TypeFlagsEnumLike != 0:
	case t.Flags()&checker.TypeFlagsNumberLike != 0:
		v.Intrinsic = ir.Number
	case t.Flags()&checker.TypeFlagsStringLike != 0:
		v.Intrinsic = ir.String
	case t.Flags()&checker.TypeFlagsBooleanLike != 0:
		v.Intrinsic = ir.Boolean
	case t.ObjectFlags()&checker.ObjectFlagsClassOrInterface != 0:
		sym := t.Symbol()
		if sym != nil && len(sym.Declarations()) == 1 {
			d := sym.Declarations()[0]
			if ast.IsClassDeclaration(d) || ast.IsInterfaceDeclaration(d) {
				v.Declaration = sourceName(d)
			}
		}
	}
	return v
}

// The receiver of a rejected access can still have a known type. Only
// expose the exact two alternatives of a stable, explicitly bound alias.
func optionalAlias(c *checker.Checker, recv *ast.Node, t *checker.Type) bool {
	d := uniqueValueDeclaration(c.GetSymbolAtLocation(recv))
	if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Type() != nil || d.End() >= recv.End() || d.Initializer() == nil || !ast.IsPropertyAccessExpression(d.Initializer()) || ast.GetSourceFileOfNode(d) != ast.GetSourceFileOfNode(recv) {
		return false
	}
	return c.GetTypeAtLocation(d.Name()) == t && c.GetTypeAtLocation(d.Initializer()) == t && !conflictingReceiver(c, recv) && !conflictingReceiver(c, d.Initializer()) && checkedValue(ir.ExpressionKey{}, c.GetNonNullableType(t)).Declaration.Path != ""
}

// +spec=A contextual parameter and the load using it have independent
// types. Never copy a flow-narrowed type back to the declaration.
// +link=component://docs/compiler/analysis.md#上下文类型
func (b flowChecks) recordExpression(ctx context.Context, c *checker.Checker, site pkg.MemberSite, recv *ast.Node, t *checker.Type, optional bool) error {
	if b.Expressions == nil {
		return nil
	}
	at := pkg.Location{Path: site.Path, StartByte: site.ReceiverStartByte, EndByte: site.ReceiverEndByte}
	if _, ok := b.Expressions[at]; ok {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	key := ir.ExpressionKey{Path: at.Path, Span: ir.Span{Start: at.StartByte, End: at.EndByte}}
	expr := Expression{Value: b.inputType(c, key, t)}
	if optional {
		expr.Value = checkedValue(key, c.GetNonNullableType(t))
		expr.Value.MayBeUndefined = !ast.IsOptionalChainRoot(recv.Parent)
	}
	if expr.Value.Parameter.Valid() {
		if err := b.constrainedReceiver(c, t, &expr); err != nil {
			return err
		}
	}
	if err := b.expressionInputs(c, recv, &expr, optional); err != nil {
		return err
	}
	if ast.IsElementAccessExpression(recv) {
		if err := b.indexUpdate(ctx, c, recv, &expr); err != nil {
			return err
		}
	}
	b.Expressions[at] = expr
	return nil
}

// +spec=Only the sole reachable new expression of a checked direct
// return supplies this result. A narrowing at the caller cannot affect it.
// +link=component://docs/compiler/analysis.md#函数摘要
func (b *Batch) recordReturn(ctx context.Context, c *checker.Checker, origins receiverOrigins, site pkg.MemberSite, operand *ast.Node, input Projection, proof pkg.ReceiverType) error {
	if !ast.IsNewExpression(operand) || proof.Class.Path == "" {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	if origins.constructedClass(ctx, c, operand) != proof.Class {
		return nil
	}
	fn := ast.GetContainingFunction(operand)
	decl := sourceName(fn)
	if decl.Path == "" || decl.Path != input.Operand.Path {
		return nil
	}
	t := c.GetTypeAtLocation(operand)
	if t.Symbol() == nil || len(t.Symbol().Declarations()) != 1 || len(t.Symbol().Declarations()[0].TypeParameters()) != 0 {
		return nil
	}
	value := checkedValue(expressionKey(decl.Path, operand, ir.ExpressionType), t)
	if value.Declaration != proof.Class {
		return nil
	}
	result := CheckedValue{Key: ir.ResultKey(decl.Path, ir.Span{Start: decl.StartByte, End: decl.EndByte}), Declaration: proof.Class, Inputs: []ir.ExpressionKey{value.Key}}
	at := pkg.Location{Path: site.Path, StartByte: site.ReceiverStartByte, EndByte: site.ReceiverEndByte}
	call := CheckedValue{Key: ir.ExpressionKey{Path: at.Path, Span: ir.Span{Start: at.StartByte, End: at.EndByte}}, Declaration: proof.Class, Inputs: []ir.ExpressionKey{result.Key}}
	b.Expressions[at] = Expression{Value: call, Inputs: []CheckedValue{value, result}}
	return nil
}

// +spec=Namespace reads and direct imports share the source declaration.
// The adapter will also check its value binding before recording any inputs.
// +link=component://docs/compiler/analysis.md#声明类型
func (b *Batch) expressionInputs(c *checker.Checker, recv *ast.Node, expr *Expression, optional bool) error {
	if ast.IsCallExpression(recv) {
		if len(b.SummaryTypes) > 0 && b.summaryID(c.GetTypeAtLocation(recv)) != "" {
			if err := b.charge(); err != nil {
				return err
			}
			if owner, indexed := indexedFactory(c, recv); indexed && owner != nil {
				expr.Value.Application = ir.SourceLocation{Path: expr.Value.Key.Path, Span: expr.Value.Key.Span}
			}
		}
		if err := b.returnQuery(c, recv, expr); err != nil {
			return err
		}
		return b.constructorInput(c, recv, expr)
	}
	name := recv
	if ast.IsPropertyAccessExpression(recv) {
		if len(b.Queries.ReceiverSlots) > 0 {
			if err := b.projectedProperty(c, recv, expr); err != nil {
				return err
			}
		}
		name = recv.Name()
	}
	if ast.IsElementAccessExpression(recv) {
		return b.indexInputs(c, recv, &expr.Value, expr)
	}
	if !ast.IsIdentifier(name) {
		return nil
	}
	d := uniqueValueDeclaration(runtimeTarget(c, c.GetSymbolAtLocation(name)))
	if d == nil || !(ast.IsVariableDeclaration(d) || ast.IsParameterDeclaration(d) || ast.IsBindingElement(d)) || !ast.IsIdentifier(d.Name()) {
		return nil
	}
	loc := sourceName(d)
	if loc.Path == "" || loc.Path != expr.Value.Key.Path && !(ast.IsVariableDeclaration(d) && ast.IsVarConst(d)) {
		return nil
	}
	key := ir.DeclarationTypeKey(loc.Path, ir.Span{Start: loc.StartByte, End: loc.EndByte})
	expr.Value.Inputs = []ir.ExpressionKey{key}
	if len(b.SummaryTypes) > 0 && (ast.IsVariableDeclaration(d) || ast.IsParameterDeclaration(d)) && d.Type() != nil && ast.IsTypeReferenceNode(d.Type()) && len(d.Type().TypeArguments()) > 0 && b.summaryID(c.GetTypeAtLocation(recv)) != "" && c.GetTypeFromTypeNode(d.Type()) == c.GetTypeAtLocation(recv) {
		expr.Value.Application = ir.SourceLocation{Path: loc.Path, Span: expressionKey(loc.Path, d.Type(), ir.ExpressionType).Span}
	}
	if cached, ok := b.declarations[key]; ok {
		expr.Inputs = append(expr.Inputs, cached.values...)
		expr.Signatures = append(expr.Signatures, cached.signatures...)
		return nil
	}
	first, firstSignature := len(expr.Inputs), len(expr.Signatures)
	if err := b.charge(); err != nil {
		return err
	}

	declared := b.inputType(c, key, c.GetTypeAtLocation(d.Name()))

	if ast.IsParameterDeclaration(d) && d.Type() == nil && d.Initializer() == nil && ast.IsFunctionExpressionOrArrowFunction(d.Parent) {
		if err := b.charge(); err != nil {
			return err
		}
		if c.GetContextualType(d.Parent, checker.ContextFlagsNone) != nil {
			expected := declared
			expected.Key.Role = ir.ExpectedType
			if err := b.callbackInputs(c, d, &expected, expr); err != nil {
				return err
			}
			declared.Inputs = []ir.ExpressionKey{expected.Key}
			expr.Inputs = append(expr.Inputs, expected)
		}
	}
	if ast.IsBindingElement(d) {
		if err := b.bindingInput(c, d, &declared, expr, nil); err != nil {
			return err
		}
	}

	if ast.IsVariableDeclaration(d) && ast.IsVarConst(d) && d.Type() == nil && d.Initializer() != nil {
		if err := b.charge(); err != nil {
			return err
		}
		input := expressionKey(loc.Path, d.Initializer(), ir.ExpressionType)
		var value CheckedValue
		if optional {
			value = CheckedValue{Key: input, Declaration: expr.Value.Declaration, MayBeUndefined: true}
			declared = value
			declared.Key = key
		} else {
			value = checkedValue(input, c.GetTypeAtLocation(d.Initializer()))
		}
		if err := b.initializerInputs(c, d.Initializer(), &value, expr); err != nil {
			return err
		}
		declared.Inputs = []ir.ExpressionKey{input}
		expr.Inputs = append(expr.Inputs, value)
	}
	expr.Inputs = append(expr.Inputs, declared)
	if b.declarations == nil {
		b.declarations = map[ir.ExpressionKey]declarationInputs{}
	}
	b.declarations[key] = declarationInputs{values: expr.Inputs[first:], signatures: expr.Signatures[firstSignature:]}
	return nil
}
