package tsprogram

import (
	"context"
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/pkg"
)

type tupleSource struct {
	node *ast.Node
	typ  *checker.Type
}

// +spec=The consumer must visit the fixed positions, or read the result of
// a cache assignment in a specific position. A union alone has no sources.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
func (b *Batch) projectTuple(ctx context.Context, c *checker.Checker, origins receiverOrigins, site pkg.MemberSite, recv, name *ast.Node, t *checker.Type) (bool, error) {
	access := name.Parent
	if b.Expressions == nil || t == nil || !ast.IsPropertyAccessExpression(access) || !ast.IsCallExpression(access.Parent) || access.Parent.Expression() != access {
		return false, nil
	}
	id := recv
	settled := t.IsUnion() && ast.IsPropertyAccessExpression(id) && id.Name().Text() == "value"
	if settled {
		id = id.Expression()
	}
	if !ast.IsIdentifier(id) {
		return false, nil
	}
	d := uniqueValueDeclaration(c.GetSymbolAtLocation(id))
	if d == nil || !ast.IsBindingElement(d) && !t.IsUnion() {
		return false, nil
	}
	switch d.Kind {
	case ast.KindVariableDeclaration, ast.KindParameter:
		if d.Type() != nil {
			return false, nil
		}
	case ast.KindBindingElement:
	default:
		return false, nil
	}
	if d.Initializer() != nil || d.End() >= id.End() || ast.GetContainingFunction(d) != ast.GetContainingFunction(id) {
		return false, nil
	}
	// A narrowed iteration variable can retain a union with one inherited
	// method. Its excluded slots cannot invalidate that use-site proof.
	if t.IsUnion() && id == recv && t != c.GetTypeAtLocation(d.Name()) {
		return false, nil
	}
	var values []tupleSource
	var err error
	switch {
	case !settled && ast.IsBindingElement(d) && ast.IsArrayBindingPattern(d.Parent):
		values, err = b.cacheSources(c, d, t)
	case ast.IsVariableDeclaration(d) && ast.IsVarConst(d) && ast.IsForOfStatement(d.Parent.Parent):
		if settled {
			for _, part := range c.GetTypeAtLocation(id).Distributed() {
				if err := b.charge(); err != nil {
					return false, err
				}
				if !bundledSymbol(part.Symbol()) || part.Symbol().Name() != "PromiseFulfilledResult" {
					return false, nil
				}
			}
		}
		values, err = b.iteratedTuple(c, d.Parent.Parent.Expression(), settled)
	case !settled && ast.IsParameterDeclaration(d):
		values, err = b.mappedTuple(c, d)
	}
	if values == nil || err != nil {
		return false, err
	}
	if b.Projections == nil {
		b.Projections = make(map[pkg.MemberSite][]Projection)
	}
	// Every required invocation must succeed. Leave a gap on partial evidence.
	b.Projections[site] = nil
	if !stableReceiver(c, t, recv) || conflictingReceiver(c, recv) || c.IsNullableType(t) {
		return true, nil
	}
	var allowed map[*checker.Type]bool
	if t.IsUnion() {
		allowed = map[*checker.Type]bool{}
		for _, part := range t.Types() {
			if err := b.charge(); err != nil {
				return false, err
			}
			allowed[part] = true
		}
	}
	var inputs []Projection
	var proofs []pkg.ReceiverType
	for _, v := range values {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := b.charge(); err != nil {
			return false, err
		}
		if v.typ == nil || v.typ.IsUnion() || v.typ.IsIntersection() || v.typ.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 || c.IsNullableType(v.typ) || conflictingReceiver(c, v.node) {
			return true, nil
		}
		if allowed != nil && !allowed[v.typ] {
			return true, nil
		}
		prop := c.GetPropertyOfType(v.typ, site.Name)
		if prop == nil || prop.Flags()&ast.SymbolFlagsMethod == 0 || !applicableMethod(c, v.typ, access, access.Parent) {
			return true, nil
		}
		proof, ok := sourceMember(c, v.typ, v.node, c.GetRootSymbols(prop))
		if !ok {
			return true, nil
		}
		proof, ok = origins.factoryProof(ctx, c, v.node, proof)
		if !ok {
			return true, nil
		}
		inputs = append(inputs, Projection{Operand: sourceToken(v.node)})
		proofs = append(proofs, proof)
	}
	b.Projections[site] = inputs
	b.Evidence[site] = MemberEvidence{Operands: proofs}
	return true, nil
}

// +spec=The checker may retain either of two structurally compatible
// promises. Check both sources at this slot unless the read was narrowed.
// +link=component://docs/frontend/typescript.md#局部值的来源
func (b *Batch) cacheSources(c *checker.Checker, d *ast.Node, t *checker.Type) ([]tupleSource, error) {
	root := d.Parent.Parent
	if d.AsBindingElement().DotDotDotToken != nil || !ast.IsVariableDeclaration(root) || !ast.IsVarConst(root) || root.Type() != nil || root.Initializer() == nil || !ast.IsAwaitExpression(root.Initializer()) {
		return nil, nil
	}
	if err := b.charge(); err != nil {
		return nil, err
	}
	array, slots := promiseTuple(c, root.Initializer().Expression(), "all")
	i := slices.Index(d.Parent.Elements(), d)
	if i < 0 || i >= len(slots) {
		return nil, nil
	}
	expr := ast.SkipParentheses(array.Elements()[i])
	if !ast.IsBinaryExpression(expr) || expr.AsBinaryExpression().OperatorToken.Kind != ast.KindQuestionQuestionEqualsToken {
		return nil, nil
	}
	left, right := expr.AsBinaryExpression().Left, expr.AsBinaryExpression().Right
	lhs := c.GetTypeAtLocation(left)
	if !c.IsNullableType(lhs) {
		return nil, nil
	}
	invalid := []tupleSource{}
	old, next := c.GetNonNullableType(lhs), c.GetTypeAtLocation(right)
	prior := promiseValue(c, old)
	if prior == nil {
		return nil, nil
	}
	key := left
	if ast.IsPropertyAccessExpression(left) {
		key = left.Name()
	}
	decl := uniqueValueDeclaration(c.GetSymbolAtLocation(key))
	if decl == nil || ast.HasModifier(decl, ast.ModifierFlagsReadonly) || ast.IsVariableDeclaration(decl) && ast.IsVarConst(decl) {
		return invalid, nil
	}
	if slots[i] != c.GetTypeAtLocation(expr) || !c.IsTypeAssignableTo(next, old) || !validTupleItem(right) {
		return invalid, nil
	}
	replacement := promiseValue(c, next)
	// A guard at the use site can narrow the binding independently.
	if t != c.GetTypeAtLocation(d.Name()) {
		return nil, nil
	}
	if replacement == nil || t != prior && t != replacement {
		return invalid, nil
	}
	return []tupleSource{{left, prior}, {right, replacement}}, nil
}

func promiseValue(c *checker.Checker, t *checker.Type) *checker.Type {
	if !bundledSymbol(t.Symbol()) || t.Symbol().Name() != "Promise" {
		return nil
	}
	value := c.GetPromisedTypeOfPromise(t)
	if value == nil || c.GetPropertyOfType(value, "then") != nil {
		return nil
	}
	return value
}

func validTupleItem(n *ast.Node) bool {
	return ast.IsIdentifier(n) || ast.IsNewExpression(n) || ast.IsCallExpression(n)
}

func (b *Batch) iteratedTuple(c *checker.Checker, seq *ast.Node, settled bool) ([]tupleSource, error) {
	if err := b.charge(); err != nil {
		return nil, err
	}
	if ast.IsIdentifier(seq) {
		d := uniqueValueDeclaration(c.GetSymbolAtLocation(seq))
		if d == nil {
			return nil, nil
		}
		if ast.IsParameterDeclaration(d) && !settled {
			t := c.GetTypeAtLocation(seq)
			if !checker.IsTupleType(t) || !t.Target().AsTupleType().IsReadonly() {
				return nil, nil
			}
			var out []tupleSource
			args := c.GetTypeArguments(t)
			for i, slot := range t.Target().AsTupleType().ElementInfos() {
				if err := b.charge(); err != nil {
					return nil, err
				}
				if slot.TupleElementFlags() != checker.ElementFlagsRequired || i >= len(args) {
					return nil, nil
				}
				out = append(out, tupleSource{seq, args[i]})
			}
			return out, nil
		}
		if !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Type() != nil || d.Initializer() == nil || d.End() >= seq.End() {
			return nil, nil
		}
		if ok, err := b.soleTupleUse(c, d, seq); err != nil || !ok {
			return nil, err
		}
		seq = ast.SkipParentheses(d.Initializer())
	}
	if !ast.IsAwaitExpression(seq) {
		if settled {
			return nil, nil
		}
		return b.literalTuple(c, seq)
	}
	method := "all"
	if settled {
		method = "allSettled"
	}
	list, slots := promiseTuple(c, seq.Expression(), method)
	if list == nil {
		return nil, nil
	}
	return b.tupleItems(c, list, slots, true)
}

func (b *Batch) literalTuple(c *checker.Checker, expr *ast.Node) ([]tupleSource, error) {
	if !ast.IsConstAssertion(expr) {
		return nil, nil
	}
	array := ast.SkipParentheses(expr.Expression())
	tuple := c.GetTypeAtLocation(expr)
	if !ast.IsArrayLiteralExpression(array) || !checker.IsTupleType(tuple) || len(array.Elements()) != len(c.GetTypeArguments(tuple)) {
		return nil, nil
	}
	return b.tupleItems(c, array, c.GetTypeArguments(tuple), false)
}

func (b *Batch) tupleItems(c *checker.Checker, array *ast.Node, slots []*checker.Type, await bool) ([]tupleSource, error) {
	var out []tupleSource
	for i, n := range array.Elements() {
		if err := b.charge(); err != nil {
			return nil, err
		}
		t := slots[i]
		if !validTupleItem(n) || t != c.GetTypeAtLocation(n) {
			return nil, nil
		}
		if await && c.GetPropertyOfType(t, "then") != nil {
			t = promiseValue(c, t)
		}
		out = append(out, tupleSource{n, t})
	}
	return out, nil
}

func (b *Batch) mappedTuple(c *checker.Checker, d *ast.Node) ([]tupleSource, error) {
	fn := d.Parent
	if !ast.IsFunctionExpressionOrArrowFunction(fn) || fn.Parameters()[0] != d {
		return nil, nil
	}
	if err := b.charge(); err != nil {
		return nil, err
	}
	outer := fn.Parent
	if !arrayMapper(c, outer, "map") || outer.Arguments()[0] != fn {
		return nil, nil
	}
	inner := outer.Expression().Expression()
	if !arrayMapper(c, inner, "flatMap") {
		return nil, nil
	}
	cb := ast.SkipParentheses(inner.Arguments()[0])
	if !ast.IsArrowFunction(cb) || cb.Type() != nil || ast.IsAsyncFunction(cb) {
		return nil, nil
	}
	return b.literalTuple(c, ast.SkipParentheses(cb.Body()))
}

func arrayMapper(c *checker.Checker, call *ast.Node, method string) bool {
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || len(call.Arguments()) != 1 || len(call.TypeArguments()) != 0 || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	target := call.Expression()
	if target.Name().Text() != method || !bundledSymbol(c.GetSymbolAtLocation(target.Name())) || !c.IsArrayType(c.GetTypeAtLocation(target.Expression())) || conflictingReceiver(c, call) {
		return false
	}
	sig := c.GetResolvedSignature(call)
	return sig != nil && sig.Declaration() != nil && consistentArguments(c, call, sig)
}
