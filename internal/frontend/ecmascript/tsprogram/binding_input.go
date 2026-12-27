package tsprogram

import (
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/bundled"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func expressionKey(path string, n *ast.Node, role ir.ExpressionRole) ir.ExpressionKey {
	return ir.ExpressionKey{Path: path, Span: ir.Span{Start: scanner.GetTokenPosOfNode(n, ast.GetSourceFileOfNode(n), false), End: n.End()}, Role: role}
}

// +tmp:text=`v7.1.2 Promise.all([missing,pending]) resolves a fixed tuple input but returns Promise<any>`,until=`the checker preserves independent awaited output slots`
// Only the selected bundled tuple overload can supply this slot. No
// substitution, thenable unwrapping or user-defined overload is inferred.
// +case=component://internal/compiler/pipeline/arguments_test.go
func (b *Batch) awaitedSlot(c *checker.Checker, recv *ast.Node, t *checker.Type) (*checker.Type, error) {
	if b.Expressions == nil || t == nil || t.Flags()&checker.TypeFlagsAny == 0 {
		return t, nil
	}
	name := recv
	offset := 0
	rest := ast.IsElementAccessExpression(recv)
	if rest {
		var ok bool
		offset, ok = literalOffset(recv)
		if !ok {
			return t, nil
		}
		name = recv.Expression()
	}
	if !ast.IsIdentifier(name) {
		return t, nil
	}
	sym := c.GetSymbolAtLocation(name)
	d := uniqueValueDeclaration(sym)
	if d == nil || !ast.IsBindingElement(d) || !ast.IsArrayBindingPattern(d.Parent) || d.Initializer() != nil || (d.AsBindingElement().DotDotDotToken != nil) != rest {
		return t, nil
	}
	root := d.Parent.Parent
	if !ast.IsVariableDeclaration(root) || !ast.IsVarConst(root) || root.Type() != nil || root.End() >= recv.End() || root.Initializer() == nil || !ast.IsAwaitExpression(root.Initializer()) {
		return t, nil
	}
	call := root.Initializer().Expression()
	if err := b.charge(); err != nil {
		return nil, err
	}
	array, args := promiseTuple(c, call, "all")
	slot := slices.Index(d.Parent.Elements(), d)
	if array == nil || slot < 0 || slot >= len(args) {
		return t, nil
	}
	if rest {
		if offset >= len(array.Elements())-slot || slot != len(d.Parent.Elements())-1 || ast.GetContainingFunction(d) != ast.GetContainingFunction(name) {
			return t, nil
		}
		// A const rest binding is still a mutable array. Limit recovery
		// to a single use so that no intervening alias or write can
		// change its slot. Normal SDK tuple reads need no compensation.
		if ok, err := b.soleTupleUse(c, root, name); err != nil || !ok {
			return t, err
		}
		slot += offset
	}
	source := array.Elements()[slot]
	if !(ast.IsIdentifier(source) || ast.IsCallExpression(source)) || conflictingReceiver(c, source) {
		return t, nil
	}
	if ast.IsCallExpression(source) {
		resolved := c.GetResolvedSignature(source)
		if resolved == nil || !consistentArguments(c, source, resolved) {
			return t, nil
		}
	}
	if err := b.charge(); err != nil {
		return nil, err
	}
	input := c.GetTypeAtLocation(source)
	if input != args[slot] {
		return t, nil
	}
	value := promiseValue(c, input)
	if value == nil || value.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 || c.IsNullableType(value) {
		return t, nil
	}
	return value, nil
}

// The SDK must select the bundled tuple overload whose sole input
// type parameter is the literal itself, with no displaced positions.
func promiseTuple(c *checker.Checker, call *ast.Node, method string) (*ast.Node, []*checker.Type) {
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || len(call.TypeArguments()) != 0 || len(call.Arguments()) != 1 || !ast.IsPropertyAccessExpression(call.Expression()) {
		return nil, nil
	}
	target := call.Expression()
	if !ast.IsIdentifier(target.Expression()) || target.Name().Text() != method || !bundledSymbol(c.GetSymbolAtLocation(target.Expression())) || !bundledSymbol(c.GetSymbolAtLocation(target.Name())) {
		return nil, nil
	}
	array := call.Arguments()[0]
	if !ast.IsArrayLiteralExpression(array) || slices.ContainsFunc(array.Elements(), ast.IsSpreadElement) {
		return nil, nil
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() == nil || len(sig.Parameters()) != 1 || sig.Target() == nil || len(sig.Target().Parameters()) != 1 || len(sig.Target().TypeParameters()) != 1 {
		return nil, nil
	}
	fn := sig.Declaration()
	if !ast.IsMethodSignatureDeclaration(fn) || !ast.IsInterfaceDeclaration(fn.Parent) || fn.Parent.Name().Text() != "PromiseConstructor" || fn.Name().Text() != method || !bundled.IsBundled(ast.GetSourceFileOfNode(fn).FileName().AsString()) {
		return nil, nil
	}
	if c.GetTypeOfSymbol(sig.Target().Parameters()[0]) != sig.Target().TypeParameters()[0] {
		return nil, nil
	}
	tuple := c.GetTypeOfSymbol(sig.Parameters()[0])
	if !checker.IsTupleType(tuple) {
		return nil, nil
	}
	args := c.GetTypeArguments(tuple)
	if len(args) != len(array.Elements()) {
		return nil, nil
	}
	return array, args
}

func (b *Batch) soleTupleUse(c *checker.Checker, root, name *ast.Node) (bool, error) {
	sym := c.GetSymbolAtLocation(name)
	block := ast.FindAncestorKind(root, ast.KindBlock)
	if sym == nil || sym.ValueDeclaration() == nil || block == nil || block != ast.FindAncestorKind(name, ast.KindBlock) {
		return false, nil
	}
	var err error
	var other func(*ast.Node) bool
	other = func(ref *ast.Node) bool {
		if err = b.charge(); err != nil {
			return true
		}
		if ast.IsIdentifier(ref) {
			if ref == sym.ValueDeclaration().Name() || ref == name || ref.Text() != name.Text() {
				return false
			}
			if ast.IsShorthandPropertyAssignment(ref.Parent) && c.GetShorthandAssignmentValueSymbol(ref.Parent) == sym {
				return true
			}
			return c.GetSymbolAtLocation(ref) == sym
		}
		return ref.ForEachChild(other)
	}
	used := block.ForEachChild(other)
	return !used, err
}

// +spec=Read a source slot only when the SDK resolved the library
// method and its input agrees with the binding element's checked type.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
func (b *Batch) bindingInput(c *checker.Checker, d *ast.Node, declared *CheckedValue, out *Expression, rest *restRead) error {
	if !ast.IsArrayBindingPattern(d.Parent) || (d.AsBindingElement().DotDotDotToken != nil) != (rest != nil) || d.Initializer() != nil {
		return nil
	}
	root := d.Parent.Parent
	if !ast.IsVariableDeclaration(root) {
		return nil
	}
	slot := slices.Index(d.Parent.Elements(), d)
	if slot < 0 {
		return nil
	}
	var call *ast.Node
	if list := root.Parent; ast.IsVariableDeclarationList(list) && ast.IsForOfStatement(list.Parent) {
		call = list.Parent.Expression()
	} else if init := root.Initializer(); init != nil && ast.IsAwaitExpression(init) {
		call = init.Expression()
	}
	if call == nil || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) || ast.IsOptionalChain(call) {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() == nil || !ast.IsMethodSignatureDeclaration(sig.Declaration()) || !bundled.IsBundled(ast.GetSourceFileOfNode(sig.Declaration()).FileName().AsString()) {
		return nil
	}
	fn := sig.Declaration()
	if !ast.IsInterfaceDeclaration(fn.Parent) || !ast.IsIdentifier(fn.Name()) {
		return nil
	}
	var source *ast.Node
	var input *checker.Type
	promise := false
	if err := b.charge(); err != nil {
		return err
	}
	switch fn.Parent.Name().Text() {
	case "Map", "ReadonlyMap":
		if fn.Name().Text() != "entries" || len(call.Arguments()) != 0 || root.Initializer() != nil {
			return nil
		}
		receiver := call.Expression().Expression()
		if !ast.IsIdentifier(receiver) {
			return nil
		}
		storage := uniqueValueDeclaration(c.GetSymbolAtLocation(receiver))
		if storage == nil || !(ast.IsParameterDeclaration(storage) || ast.IsVariableDeclaration(storage)) {
			return nil
		}
		source = storage.Type()
		if source == nil || !ast.IsTypeReferenceNode(source) || slot >= len(source.TypeArguments()) || c.GetTypeFromTypeNode(source) != c.GetTypeAtLocation(receiver) {
			return nil
		}
		if owner := c.GetSymbolAtLocation(source.AsTypeReferenceNode().TypeName); owner == nil || owner != c.GetSymbolAtLocation(fn.Parent.Name()) {
			return nil
		}
		if rest != nil {
			// The SDK has already checked both the rest tuple and this read.
			// Retain the offset into the original application without touching
			// any other position.
			if !ast.IsVarConst(root) || root.Type() != nil || sourceName(storage).Path != declared.Key.Path || rest.index >= len(source.TypeArguments())-slot {
				return nil
			}
			tail := c.GetTypeAtLocation(d.Name())
			if !checker.IsTupleType(tail) || tail != c.GetTypeAtLocation(rest.read.Expression()) {
				return nil
			}
			args := c.GetTypeArguments(tail)
			if len(args) != len(source.TypeArguments())-slot {
				return nil
			}
			input = c.GetTypeFromTypeNode(source.TypeArguments()[slot+rest.index])
			if args[rest.index] != input || input != c.GetTypeAtLocation(rest.read) {
				return nil
			}
			key := expressionKey(declared.Key.Path, source, ir.TypeArgument)
			declared.Intrinsic = ir.Tuple
			declared.TupleView = &ir.TupleView{Start: slot, Split: len(source.TypeArguments()), Prefix: ir.Type{Intrinsic: ir.Tuple, Confidence: ir.Constrained, TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: key.Path, Span: key.Span}}}}
			key.Slot = slot + rest.index
			rest.value.Inputs = append(rest.value.Inputs, key)
			out.Inputs = append(out.Inputs, *declared, checkedValue(key, input))
			return nil
		}
		input = c.GetTypeFromTypeNode(source.TypeArguments()[slot])
		if input != c.GetTypeAtLocation(d.Name()) {
			return nil
		}
	case "PromiseConstructor":
		if rest != nil || fn.Name().Text() != "all" || len(call.Arguments()) != 1 || root.Initializer() == nil {
			return nil
		}
		source = call.Arguments()[0]
		if !ast.IsArrayLiteralExpression(source) || slot >= len(source.Elements()) || slices.ContainsFunc(source.Elements()[:slot+1], ast.IsSpreadElement) {
			return nil
		}
		input = c.GetPromisedTypeOfPromise(c.GetTypeAtLocation(source.Elements()[slot]))
		if input == nil {
			return nil
		}
		if actual := c.GetTypeAtLocation(d.Name()); actual != input {
			// Reached only after awaitedSlot validated the input against the
			// instantiated tuple and the member proof survived flow checks.
			if actual.Flags()&checker.TypeFlagsAny == 0 {
				return nil
			}
			*declared = checkedValue(declared.Key, input)
			out.Value = checkedValue(out.Value.Key, input)
			out.Value.Inputs = []ir.ExpressionKey{declared.Key}
		}
		promise = true
	default:
		return nil
	}
	key := expressionKey(declared.Key.Path, source, ir.TypeArgument)
	key.Slot = slot
	value := checkedValue(key, input)
	if promise {
		value.Layers = []ir.TypeLayer{ir.PromiseLayer}
	}
	declared.Inputs = append(declared.Inputs, key)
	out.Inputs = append(out.Inputs, value)
	return nil
}
