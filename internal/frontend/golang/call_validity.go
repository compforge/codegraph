package golang

import (
	"errors"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
)

type callValidity uint8

const (
	callUnknown callValidity = iota
	callAccepted
	callRejected
)

// Positions belong to one package view. Errors from a test view must
// not change the validity of a production invocation.
type diagnosticPositions []token.Pos

func (d diagnosticPositions) within(expr ast.Expr) bool {
	i, _ := slices.BinarySearch(d, expr.Pos())
	return i < len(d) && d[i] < expr.End()
}

// +spec=Only a rejected call excludes its operands from callback and
// interface argument flow. Unknown inputs retain independent evidence.
// +link=component://docs/frontend/go.md#语言能力与限制
func (c *checker) callValidity(pkg *types.Package, info *types.Info, call *ast.CallExpr, sig *types.Signature, diagnostics diagnosticPositions) callValidity {
	if !diagnostics.within(call) {
		return callAccepted
	}
	// CheckExpr isolates the call from demands on its result, e.g.
	// assigning a void invocation. Reuse the checked package and scope.
	if types.CheckExpr(c.fset, pkg, call.Pos(), call, nil) == nil {
		return callAccepted
	}
	if len(call.Args) == 1 {
		if nested, ok := ast.Unparen(call.Args[0]).(*ast.CallExpr); ok {
			t := info.TypeOf(nested)
			if _, tuple := t.(*types.Tuple); tuple || !validType(t) {
				return callUnknown
			}
		}
	}
	if len(call.Args) != sig.Params().Len() {
		return callRejected
	}
	// Even a rejected SDK expression can contain holes. An independent
	// contradiction overrides those holes regardless of operand order.
	// The checked signature describes the operands of a method value,
	// function literal or alias too. Only direct function calls can also
	// validate type arguments against the original generic declaration.
	evidence := callAccepted
	id := operandName(call.Fun)
	if fn, ok := info.Uses[id].(*types.Func); ok && fn.Signature().Recv() == nil {
		evidence = c.typeArguments(info, call, id, fn.Signature())
		if evidence == callRejected {
			return callRejected
		}
	} else if diagnostics.within(call.Fun) {
		evidence = callUnknown
	}
	for i, arg := range call.Args {
		actual, formal := info.TypeOf(arg), sig.Params().At(i).Type()
		switch c.valueArgument(actual, formal) {
		case callRejected:
			return callRejected
		case callUnknown:
			evidence = callUnknown
			continue
		}
		if diagnostics.within(arg) {
			// An inference conflict is reported on the operand itself.
			// Its known result can conflict even when checking the operand
			// alone also diagnoses a missing input inside it.
			err := types.CheckExpr(c.fset, pkg, arg.Pos(), arg, nil)
			if err == nil {
				return callRejected
			}
			_, atOperand := slices.BinarySearch(diagnostics, arg.Pos())
			if nested, ok := err.(types.Error); ok && atOperand && nested.Pos > arg.Pos() && nested.Pos < arg.End() {
				return callRejected
			}
			evidence = callUnknown
		}
	}
	if evidence == callUnknown {
		return callUnknown
	}
	// The SDK rejected a complete invocation, including cases where
	// no instance was produced (e.g. conflicting inference).
	return callRejected
}

func (c *checker) typeArguments(info *types.Info, call *ast.CallExpr, id *ast.Ident, decl *types.Signature) callValidity {
	_, explicit := goTypeApplication(call.Fun)
	if len(explicit) > decl.TypeParams().Len() {
		return callRejected
	}
	for _, arg := range explicit {
		if c.incomplete(info.TypeOf(arg)) {
			return callUnknown
		}
	}
	// Instances can be recorded before constraint checking. Revalidate
	// complete SDK arguments even when a value operand is missing.
	if instance, ok := info.Instances[id]; ok {
		args := slices.Collect(instance.TypeArgs.Types())
		if slices.ContainsFunc(args, c.incomplete) {
			return callUnknown
		}
		if _, err := types.Instantiate(nil, decl, args, true); err != nil {
			var failure *types.ArgumentError
			if errors.As(err, &failure) && c.missingConstraint(decl.TypeParams().At(failure.Index)) {
				return callUnknown
			}
			return callRejected
		}
	}
	// A missing constraint can interrupt inference at the callee, even
	// when the parameter only occurs inside a container such as []T.
	for param := range decl.TypeParams().TypeParams() {
		if c.missingConstraint(param) {
			return callUnknown
		}
	}
	return callAccepted
}

func (c *checker) missingConstraint(param *types.TypeParam) bool {
	_, invalid := c.typeGaps(param.Constraint().Underlying())
	return invalid
}

// A nested expression may retain a known result type despite errors
// inside it. Check that independent fact before inspecting diagnostics.
func (c *checker) valueArgument(actual, formal types.Type) callValidity {
	if c.incomplete(actual) {
		return callUnknown
	}
	param, _ := types.Unalias(formal).(*types.TypeParam)
	if param != nil {
		formal = param.Underlying()
	}
	open, invalid := c.typeGaps(formal)
	// T remains a declared formal even if its constraint has holes.
	// Leave inference diagnostics on this operand visible.
	if invalid && param == nil {
		return callUnknown
	}
	// Leave open types such as []T and constraints such as S ~[]T
	// to whole-call inference.
	if open || invalid {
		return callAccepted
	}
	if param != nil {
		iface := formal.(*types.Interface)
		// Never default a constant on behalf of type inference.
		if basic, ok := actual.(*types.Basic); ok && basic.Info()&types.IsUntyped != 0 {
			return callAccepted
		}
		// A sibling may select a named type to which this operand is
		// assignable, even though its own type is outside the set.
		if !types.Satisfies(actual, iface) && !types.AssignableTo(actual, param) {
			return callRejected
		}
	} else if !types.AssignableTo(actual, formal) {
		return callRejected
	}
	return callAccepted
}
