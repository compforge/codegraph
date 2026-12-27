package tsprogram

import (
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +spec=Private names of declaration shapes are scoped to a single SDK
// source file. A same-named type in the repository has its own identity.
// +link=component://docs/frontend/typescript.md#声明环境
func (b *Batch) summaryID(t *checker.Type) string {
	if len(b.SummaryTypes) == 0 || t == nil || t.Symbol() == nil || len(t.Symbol().Declarations()) != 1 {
		return ""
	}
	d := t.Symbol().Declarations()[0]
	if !ast.IsInterfaceDeclaration(d) {
		return ""
	}
	return b.SummaryTypes[ast.GetSourceFileOfNode(d).FileName().AsString()][d.Name().Text()]
}

func (b *Batch) inputType(c *checker.Checker, key ir.ExpressionKey, t *checker.Type) CheckedValue {
	if len(b.SummaryTypes) == 0 || t == nil {
		return checkedValue(key, t)
	}
	nullable := c.IsNullableType(t)
	if nullable {
		t = c.GetNonNullableType(t)
	}
	v := checkedValue(key, t)
	if id := b.summaryID(t); id != "" {
		v = CheckedValue{Key: key, Intrinsic: ir.DeclaredIntrinsic(id)}
	}
	v.Nullable = nullable
	return v
}

// A callback obtains the indexed method signature from the factory's
// application. The callback implementation supplies no evidence for it.
func (b *Batch) indexedCallback(c *checker.Checker, fn, call *ast.Node, callback *CheckedValue, expr *Expression) error {
	base, _ := MemberOperand(ast.SkipParentheses(call.Expression()))
	if base == nil {
		return nil
	}
	path := callback.Key.Path
	base = ast.SkipParentheses(base)
	for ast.IsIdentifier(base) {
		if err := b.charge(); err != nil {
			return err
		}
		d := uniqueValueDeclaration(c.GetSymbolAtLocation(base))
		if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Type() != nil || d.Initializer() == nil || d.End() >= base.End() || sourceName(d).Path != path {
			return nil
		}
		base = ast.SkipParentheses(d.Initializer())
	}
	if !ast.IsCallExpression(base) {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	owner, ok := indexedFactory(c, base)
	if !ok || owner == nil {
		return nil
	}
	t := c.GetTypeAtLocation(base)
	id := b.summaryID(t)
	if id == "" || t.ObjectFlags()&checker.ObjectFlagsReference == 0 {
		return nil
	}
	args := c.GetTypeArguments(t)
	if len(args) != 1 || len(c.GetCallSignatures(args[0])) != 1 {
		return nil
	}
	sig := c.GetResolvedSignature(call)
	i := slices.Index(call.Arguments(), fn)
	if sig == nil || sig.Declaration() == nil || sig.Declaration().Parent != t.Symbol().Declarations()[0] || i < 0 || i >= len(sig.Parameters()) || c.GetTypeOfSymbol(sig.Parameters()[i]) != args[0] || !consistentArguments(c, call, sig) {
		return nil
	}
	key := expressionKey(path, base, ir.ExpressionType)
	result := CheckedValue{Key: key, Intrinsic: ir.DeclaredIntrinsic(id), Application: ir.SourceLocation{Path: path, Span: key.Span}}
	input := checkedValue(expressionKey(path, owner, ir.ExpressionType), c.GetTypeAtLocation(owner))
	slot := CheckedValue{Key: expressionKey(path, base, ir.TypeArgument), Intrinsic: ir.Callback, Inputs: []ir.ExpressionKey{input.Key}}
	callback.Inputs = append(callback.Inputs, slot.Key)
	expr.Inputs = append(expr.Inputs, input, result, slot)
	return nil
}

// Inline declaration arguments have no repository application. Keep
// their SDK order and strip the Promise layer only at the await site.
func (b *Batch) summaryCollection(c *checker.Checker, await *ast.Node, value *CheckedValue, expr *Expression) error {
	call := await.Expression()
	if err := b.charge(); err != nil {
		return err
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() == nil || !ast.IsCallSignatureDeclaration(sig.Declaration()) || len(b.SummaryTypes[ast.GetSourceFileOfNode(sig.Declaration()).FileName().AsString()]) == 0 || !consistentArguments(c, call, sig) {
		return nil
	}
	promise := c.GetTypeAtLocation(call)
	if !bundledSymbol(promise.Symbol()) || promise.Symbol().Name() != "Promise" {
		return nil
	}
	payload := c.GetPromisedTypeOfPromise(promise)
	if payload == nil || payload != c.GetTypeAtLocation(await) || payload.ObjectFlags()&checker.ObjectFlagsReference == 0 || !bundledSymbol(payload.Symbol()) {
		return nil
	}
	args := c.GetTypeArguments(payload)
	if len(args) == 0 {
		return nil
	}
	result := CheckedValue{Key: expressionKey(value.Key.Path, call, ir.ExpressionType), Library: payload.Symbol().Name(), Layers: []ir.TypeLayer{ir.PromiseLayer}}
	for _, arg := range args {
		if err := b.charge(); err != nil {
			return err
		}
		part := b.inputType(c, ir.ExpressionKey{}, arg)
		if part.Intrinsic == "" || part.Nullable {
			return nil
		}
		result.Operands = append(result.Operands, ir.Type{Intrinsic: part.Intrinsic, Confidence: ir.Constrained})
	}
	value.Library = result.Library
	value.Operands = result.Operands
	value.Inputs = []ir.ExpressionKey{result.Key}
	expr.Inputs = append(expr.Inputs, result)
	return nil
}

// The selected property must refer directly to a parameter of the
// checked owner. Demand only that argument of its written application.
func (b *Batch) projectedProperty(c *checker.Checker, n *ast.Node, expr *Expression) error {
	base := n.Expression()
	if !ast.IsIdentifier(base) {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	t := c.GetTypeAtLocation(base)
	id := b.summaryID(t)
	if id == "" {
		return nil
	}
	binding := uniqueValueDeclaration(c.GetSymbolAtLocation(base))
	if binding == nil || !(ast.IsParameterDeclaration(binding) || ast.IsVariableDeclaration(binding)) || sourceName(binding).Path != expr.Value.Key.Path {
		return nil
	}
	app := binding.Type()
	if app == nil || !ast.IsTypeReferenceNode(app) || c.GetTypeFromTypeNode(app) != t {
		return nil
	}
	member := c.GetPropertyOfType(t, n.Name().Text())
	if member == nil {
		return nil
	}
	roots := c.GetRootSymbols(member)
	if len(roots) != 1 || len(roots[0].Declarations()) != 1 {
		return nil
	}
	d := roots[0].Declarations()[0]
	if !ast.IsPropertySignatureDeclaration(d) || d.Type() == nil || d.Parent != t.Symbol().Declarations()[0] {
		return nil
	}
	f := ast.GetSourceFileOfNode(d)
	if !b.ReceiverSlots[f.FileName().AsString()][scanner.GetTokenPosOfNode(d, f, false)] {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	param := c.GetTypeFromTypeNode(d.Type())
	if !param.IsTypeParameter() || param.Symbol() == nil || len(param.Symbol().Declarations()) != 1 {
		return nil
	}
	slot := slices.Index(d.Parent.TypeParameters(), param.Symbol().Declarations()[0])
	if slot < 0 || slot >= len(app.TypeArguments()) {
		return nil
	}
	value := c.GetTypeFromTypeNode(app.TypeArguments()[slot])
	if value != c.GetTypeAtLocation(n) || value.Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
		return nil
	}
	path := expr.Value.Key.Path
	key := expressionKey(path, app, ir.TypeArgument)
	key.Slot = slot
	owner := CheckedValue{Key: expressionKey(path, base, ir.ExpressionType), Intrinsic: ir.DeclaredIntrinsic(id), Application: ir.SourceLocation{Path: path, Span: key.Span}}
	expr.Inputs = append(expr.Inputs, owner, b.inputType(c, key, value))
	expr.Value.Inputs = []ir.ExpressionKey{owner.Key, key}
	return nil
}
