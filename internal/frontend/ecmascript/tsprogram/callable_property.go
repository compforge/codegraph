package tsprogram

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
)

// +spec=A factory can expose a callable property through a dependency type.
// Both the property and the invoked signature need external evidence.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func (b *Batch) dependencyPropertyCall(ctx context.Context, c *checker.Checker, origins receiverOrigins, t *checker.Type, recv, name *ast.Node) (bool, error) {
	access := name.Parent
	call := access.Parent
	if !ast.IsAccessExpression(access) || !ast.IsCallExpression(call) || call.Expression() != access || t == nil || t.IsUnion() {
		return false, nil
	}
	sym := c.GetPropertyOfType(t, name.Text())
	if sym == nil || sym.Flags()&ast.SymbolFlagsProperty == 0 || sym.Flags()&ast.SymbolFlagsOptional != 0 || sym.CheckFlags()&ast.CheckFlagsPartial != 0 {
		return false, nil
	}
	// A finite mapped key has no declaration of its own. Check its declaring
	// type alias instead. An open index cannot establish a specific member.
	if sym.CheckFlags()&ast.CheckFlagsMapped != 0 && len(sym.Declarations()) == 0 {
		if !dependencyDeclaration(t.Alias().Symbol()) {
			return false, nil
		}
	} else if !dependencyDeclaration(sym) || !ast.IsPropertySignatureDeclaration(sym.Declarations()[0]) {
		return false, nil
	}
	value := c.GetTypeAtLocation(access)
	if value.IsUnion() || value.IsIntersection() {
		return false, nil
	}
	signatures := c.GetCallSignatures(value)
	if len(signatures) != 1 {
		return false, nil
	}
	d := signatures[0].Declaration()
	if d == nil || !dependencyFile(ast.GetSourceFileOfNode(d)) || HasBindingError(ast.GetSourceFileOfNode(d), d) {
		return false, nil
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() != d || len(call.TypeArguments()) > len(d.TypeParameters()) || !consistentArguments(c, call, sig) {
		return false, nil
	}
	return b.dependencyResult(ctx, c, origins, recv)
}

// +spec=A local wrapper must forward a dependency result on every branch.
// +why=A return annotation also accepts a repository object implementing the same interface.
func (b *Batch) dependencyResult(ctx context.Context, c *checker.Checker, origins receiverOrigins, n *ast.Node) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := b.charge(); err != nil {
		return false, err
	}
	source := origins.origin(ctx, c, n)
	expr := source.node
	if expr == nil || source.mixed {
		return false, nil
	}
	if ast.IsCallExpression(expr) {
		sig := c.GetResolvedSignature(expr)
		if sig == nil || sig.Declaration() == nil || !consistentArguments(c, expr, sig) {
			return false, nil
		}
		fn := sig.Declaration()
		file := ast.GetSourceFileOfNode(fn)
		if file == nil || HasBindingError(file, fn) || len(expr.TypeArguments()) > len(fn.TypeParameters()) {
			return false, nil
		}
		if dependencyFile(file) {
			// A generic identity can return the caller's own implementation.
			if fn.Type() == nil || c.GetTypeFromTypeNode(fn.Type()).Flags()&checker.TypeFlagsTypeParameter != 0 {
				return false, nil
			}
			return c.GetReturnTypeOfSignature(sig).Flags()&checker.TypeFlagsAnyOrUnknown == 0, nil
		}
		if !ast.IsFunctionDeclaration(fn) || fn.Body() == nil {
			return false, nil
		}
		expr = fn
	}
	if ok, seen := origins.dependencyResults[expr]; seen {
		return ok, nil
	}
	// Mark the declaration before following a recursive wrapper.
	origins.dependencyResults[expr] = false
	var left, right *ast.Node
	switch {
	case ast.IsFunctionDeclaration(expr):
		// Call resolution checks writes in the caller. A wrapper can also
		// replace a field before returning the object to that caller.
		stable, err := b.checkFactoryBody(ctx, expr.Body(), func(n *ast.Node) bool {
			return ast.IsDeleteExpression(n) || ast.IsAccessExpression(n) && ast.IsAssignmentTarget(n)
		})
		if err != nil || !stable {
			return false, err
		}
		right = singleReturn(expr)
		if right == nil {
			return false, nil
		}
	case ast.IsConditionalExpression(expr):
		x := expr.AsConditionalExpression()
		left, right = x.WhenTrue, x.WhenFalse
	case ast.IsNullishCoalesce(expr):
		x := expr.AsBinaryExpression()
		left, right = x.Left, x.Right
	default:
		return false, nil
	}
	if left != nil {
		if ok, err := b.dependencyResult(ctx, c, origins, left); err != nil || !ok {
			return false, err
		}
	}
	ok, err := b.dependencyResult(ctx, c, origins, right)
	origins.dependencyResults[expr] = ok
	return ok, err
}

func dependencyDeclaration(s *ast.Symbol) bool {
	if s == nil || len(s.Declarations()) != 1 {
		return false
	}
	d := s.Declarations()[0]
	file := ast.GetSourceFileOfNode(d)
	return dependencyFile(file) && !HasBindingError(file, d)
}
