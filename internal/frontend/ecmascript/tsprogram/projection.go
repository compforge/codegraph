package tsprogram

import (
	"context"
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/resource"
)

// Resolve all reaching operands before publishing evidence for the site.
// A failed projection can still prove a property declaration for navigation.
func (flow flowChecks) resolveProjection(ctx context.Context, c *checker.Checker, origins receiverOrigins, site pkg.MemberSite, recv *ast.Node, positions map[pkg.Location]*ast.Node) error {
	// Flow supplies the concrete values. Only the checker at this
	// read can exclude a missing property on another branch.
	if slices.ContainsFunc(flow.Projections[site], func(p Projection) bool { return p.RequirePresent }) {
		if err := flow.charge(); err != nil {
			return err
		}
		if !presentRead(c, recv) {
			return nil
		}
		if ok, err := flow.acceptsFlow(ctx, c, recv, false); err != nil {
			return err
		} else if !ok {
			return nil
		}
	}
	inputs := flow.Projections[site]
	if len(inputs) > 0 && inputs[0].Property == "get" && inputs[0].Call && ast.IsCallExpression(recv) && len(recv.Arguments()) == 1 {
		if err := flow.charge(); err != nil {
			return err
		}
		choice := mapBranches(c, recv)
		if choice == nil || len(inputs) != 2 || !inputs[1].Call || inputs[1].Property != "get" || positions[inputs[0].Operand] != choice.WhenTrue || positions[inputs[1].Operand] != choice.WhenFalse {
			return nil
		}
	}
	var access *projectedAccess
	use := flow.PropertyUses[site]
	if len(inputs) > 0 && (use == pkg.Reads || (use == pkg.Writes || use == ir.CallTargetUse) && ast.IsIdentifier(recv)) {
		access = &projectedAccess{}
		id := ast.SkipOuterExpressions(recv, ast.OEKParentheses|ast.OEKNonNullAssertions)
		if ast.IsIdentifier(id) {
			if ok, err := flow.acceptsFlow(ctx, c, id, use != pkg.Writes); err != nil {
				return err
			} else if ok {
				access.narrowed = c.GetTypeAtLocation(id)
			}
		}
	}
	all, err := flow.projectOperands(ctx, c, origins, site, recv, access, positions)
	if err != nil {
		return err
	}
	if len(all) > 0 {
		evidence := MemberEvidence{Operands: all}
		if access != nil {
			member := all[0].Member
			agree := !slices.ContainsFunc(all[1:], func(p pkg.ReceiverType) bool { return p.Member != member })
			switch {
			case use == ir.CallTargetUse && access.requireAgreement:
				if !agree || !access.matchesSignature(c, site.Name, member) {
					return nil
				}
				evidence.Declaration = member
			case use == pkg.Reads || use == pkg.Writes:
				field := access.fieldDeclaration(c, site.Name, recv, inputs, positions, all, use)
				if access.requireAgreement && (use == pkg.Writes || !agree) && field.Path == "" {
					return nil
				}
				if !agree || field != member {
					evidence.Declaration = field
				}
			}
		}
		if inputs[0].Factory.Path != "" {
			if ok, err := flow.returnedField(ctx, c, origins, site, recv, positions, all); err != nil {
				return err
			} else if !ok {
				return nil
			}
		}
		flow.Evidence[site] = evidence
	} else {
		var proof pkg.ReceiverType
		var ok bool
		switch {
		case ast.IsIdentifier(recv):
			proof, ok, err = flow.narrowedField(ctx, c, site, recv, inputs, positions)
		case use == pkg.Reads && ast.IsAccessExpression(recv):
			if proof, ok = nestedFieldDeclaration(c, recv, site.Name); ok {
				ok, err = flow.declaredSlot(ctx, c, recv, inputs, positions)
			}
		}
		if err != nil {
			return err
		}
		if ok {
			flow.Evidence[site] = MemberEvidence{PropertyOrigins: []pkg.ReceiverType{proof}}
			return nil
		}
	}
	return flow.arrayLoad(ctx, c, site, recv, positions)
}

// Every incoming value must support the selection. A partial list would
// turn operand order into a choice of call target.
func (flow flowChecks) projectOperands(ctx context.Context, c *checker.Checker, origins receiverOrigins, site pkg.MemberSite, recv *ast.Node, access *projectedAccess, positions map[pkg.Location]*ast.Node) ([]pkg.ReceiverType, error) {
	local := annotatedLocal(c, recv)
	inputs := flow.Projections[site]
	var all []pkg.ReceiverType
	for _, input := range inputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := flow.charge(); err != nil {
			return nil, err
		}
		operand := positions[input.Operand]
		if operand == nil {
			return nil, nil
		}
		if valid, err := flow.acceptsFlow(ctx, c, operand, false); err != nil {
			return nil, err
		} else if !valid {
			return nil, nil
		}
		proof, ok := origins.project(ctx, c, site.Name, access, recv, operand, input)
		instance := ast.IsIdentifier(recv) && ast.IsNewExpression(ast.SkipParentheses(operand)) && input.Property == "" && !input.Call && !input.MapCallback && !input.ArrayElement
		if !ok || (instance || local != nil && len(inputs) > 1) && !origins.assignedInstance(ctx, c, recv, local, operand, proof) {
			return nil, nil
		}
		if input.Return && len(inputs) == 1 && flow.Expressions != nil {
			if err := flow.recordReturn(ctx, c, origins, site, operand, input, proof); err != nil {
				return nil, err
			}
		}
		all = append(all, proof)
	}
	return all, nil
}

// +spec=At a join, constructor writes must supply actual instances of
// the declared union. Structural assignability alone does not identify
// a constructor or its implementation of a method.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func annotatedLocal(c *checker.Checker, read *ast.Node) *ast.Node {
	read = ast.SkipParentheses(read)
	if !ast.IsIdentifier(read) {
		return nil
	}
	d := uniqueValueDeclaration(c.GetSymbolAtLocation(read))
	if d == nil || !ast.IsVariableDeclaration(d) || d.Type() == nil || ast.IsVarConst(d) {
		return nil
	}
	return d
}

func (origins receiverOrigins) assignedInstance(ctx context.Context, c *checker.Checker, read, decl, value *ast.Node, proof pkg.ReceiverType) bool {
	value = ast.SkipParentheses(value)
	if !ast.IsNewExpression(value) || proof.Class.Path == "" || origins.constructedClass(ctx, c, value) != proof.Class {
		return false
	}
	t := c.GetTypeAtLocation(value)
	if decl != nil {
		declared := c.GetTypeAtLocation(decl.Type())
		actual := c.GetTypeAtLocation(read)
		if !slices.Contains(declared.Distributed(), t) || !slices.Contains(actual.Distributed(), t) {
			return false
		}
	}
	access := ast.WalkUpParenthesizedExpressions(read.Parent)
	if !ast.IsPropertyAccessExpression(access) {
		return decl == nil
	}
	call := access.Parent
	if !ast.IsCallExpression(call) || call.Expression() != access {
		return decl == nil
	}
	return applicableMethod(c, t, access, call)
}

func applicableMethod(c *checker.Checker, t *checker.Type, access, call *ast.Node) bool {
	if len(call.TypeArguments()) != 0 {
		return false
	}
	method := c.GetTypeOfPropertyOfType(t, access.Name().Text())
	if method == nil {
		return false
	}
	sigs := c.GetCallSignatures(method)
	return len(sigs) == 1 && len(sigs[0].TypeParameters()) == 0 && sigs[0].ThisParameter() == nil && consistentArguments(c, call, sigs[0])
}

func presentRead(c *checker.Checker, recv *ast.Node) bool {
	recv = ast.SkipParentheses(recv)
	base, _ := MemberOperand(recv)
	if base == nil || conflictingReceiver(c, recv) {
		return false
	}
	t := c.GetTypeAtLocation(recv)
	return t != nil && t.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever|checker.TypeFlagsVoid) == 0 && !c.IsNullableType(t)
}

func (b *Batch) charge() error {
	if b.Queries.Charge != nil {
		return b.Queries.Charge(1)
	}
	return nil
}

// +spec=The checker can narrow a nullable operand at a member access.
// Reading an optional member can locate its declaration without proving
// presence. A write also needs a compatible assignment.
// +link=component://docs/frontend/typescript.md#局部值的来源
type projectedAccess struct {
	narrowed         *checker.Type
	requireAgreement bool
}

// +spec=The callee can read a common signature even when its value is
// optional. A signature alone never establishes dispatch.
// +link=component://docs/frontend/typescript.md#被调用成员的声明
func (access projectedAccess) matchesSignature(c *checker.Checker, name string, member pkg.Location) bool {
	if access.narrowed == nil {
		return false
	}
	field := c.GetPropertyOfType(access.narrowed, name)
	if field == nil || len(field.Declarations()) != 1 {
		return false
	}
	d := field.Declarations()[0]
	return (ast.IsMethodSignatureDeclaration(d) || ast.IsPropertySignatureDeclaration(d)) && sourceName(d) == member
}

// +spec=The declared field can outlive the last value of a local.
// Check each replacement against the contextual type and preserve
// the literal member separately as the operand for value flow.
// +link=component://docs/frontend/typescript.md#局部值的来源
func (access projectedAccess) fieldDeclaration(c *checker.Checker, name string, recv *ast.Node, inputs []Projection, positions map[pkg.Location]*ast.Node, proofs []pkg.ReceiverType, use pkg.RelationKind) pkg.Location {
	if access.narrowed == nil || !ast.IsIdentifier(recv) {
		return pkg.Location{}
	}
	field := c.GetPropertyOfType(access.narrowed, name)
	if !declaredField(field) || !ast.IsPropertySignatureDeclaration(field.Declarations()[0]) {
		return pkg.Location{}
	}
	member := sourceName(field.Declarations()[0])
	local := uniqueValueDeclaration(c.GetSymbolAtLocation(recv))
	if member.Path == "" || local == nil || !ast.IsVariableDeclaration(local) {
		return pkg.Location{}
	}
	if use == pkg.Writes {
		assigned := assignedValue(c, field, recv.Parent)
		if assigned == nil || !supportsFieldWrite(c, access.narrowed, field, field, assigned) {
			return pkg.Location{}
		}
	}
	for i, proof := range proofs {
		if proof.Member == member {
			continue
		}
		if !access.checkedUpdate(c, local, positions[inputs[i].Operand], field) {
			return pkg.Location{}
		}
	}
	return member
}

func (access projectedAccess) checkedUpdate(c *checker.Checker, local, obj *ast.Node, declaration *ast.Symbol) bool {
	name := declaration.Name()
	if !ast.IsObjectLiteralExpression(obj) || !ast.IsAssignmentExpression(obj.Parent, true) || obj.Parent.AsBinaryExpression().Right != obj {
		return false
	}
	sameLocal := func(n *ast.Node) bool {
		return ast.IsIdentifier(n) && uniqueValueDeclaration(c.GetSymbolAtLocation(n)) == local
	}
	props := obj.Properties()
	if !sameLocal(obj.Parent.AsBinaryExpression().Left) || len(props) == 0 {
		return false
	}
	if ast.IsSpreadAssignment(props[0]) {
		base := ast.SkipParentheses(props[0].Expression())
		if !sameLocal(base) || c.GetTypeAtLocation(base) != access.narrowed {
			return false
		}
	} else if declaration.Flags()&ast.SymbolFlagsOptional != 0 || slices.ContainsFunc(props, ast.IsSpreadAssignment) {
		// A fresh object cannot establish that an absent slot was present.
		return false
	}
	target := c.GetContextualType(obj, checker.ContextFlagsNone)
	actual := c.GetTypeAtLocation(obj)
	if target == nil || c.GetNonNullableType(target) != access.narrowed || !c.IsTypeAssignableTo(actual, access.narrowed) {
		return false
	}
	field := c.GetPropertyOfType(actual, name)
	if field == nil || len(field.Declarations()) != 1 {
		return false
	}
	d := field.Declarations()[0]
	if d.Parent != obj || !ast.IsPropertyAssignment(d) && !ast.IsShorthandPropertyAssignment(d) {
		return false
	}
	value := c.GetTypeOfPropertyOfType(actual, name)
	return value != nil && value.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) == 0 &&
		len(c.GetCallSignatures(value)) == 0 && len(c.GetConstructSignatures(value)) == 0
}

// +spec=Resolve an actual reaching operand at its own location. Its member
// must have one admitted declaration. A bare signature never proves a call.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func (origins receiverOrigins) project(ctx context.Context, c *checker.Checker, name string, access *projectedAccess, recv, operand *ast.Node, input Projection) (pkg.ReceiverType, bool) {
	if input.ArgumentField != "" && (input.Call || input.MapCallback || input.Return || input.Property != "" || !argumentField(c, ast.SkipParentheses(recv), input.ArgumentField)) {
		return pkg.ReceiverType{}, false
	}
	if input.Return && (input.Call || input.Property != "" || input.MapCallback || !directReturn(c, ast.SkipParentheses(recv), operand)) {
		return pkg.ReceiverType{}, false
	}
	if conflictingReceiver(c, operand) {
		return pkg.ReceiverType{}, false
	}
	t := readType(c, operand)
	if t == nil {
		return pkg.ReceiverType{}, false
	}
	if input.ArrayElement {
		if input.Return || input.Call || input.Property != "" || input.ArgumentField != "" || input.MapCallback ||
			!arrayInput(c, ast.SkipParentheses(recv), operand, input.Spread) {
			return pkg.ReceiverType{}, false
		}
	} else if input.MapCallback && !input.Call {
		if !callbackResult(c, ast.SkipParentheses(recv), operand, input.Spread) {
			return pkg.ReceiverType{}, false
		}
	} else if input.Spread {
		return pkg.ReceiverType{}, false
	}
	if input.Spread {
		if !c.IsArrayType(t) && !checker.IsTupleType(t) {
			return pkg.ReceiverType{}, false
		}
		t = c.GetNumberIndexType(t)
		if t == nil {
			return pkg.ReceiverType{}, false
		}
	}
	if input.Property != "" {
		if input.MapCallback || c.IsNullableType(t) {
			return pkg.ReceiverType{}, false
		}
		s := c.GetPropertyOfType(t, input.Property)
		if s == nil || s.Flags()&ast.SymbolFlagsOptional != 0 || s.CheckFlags()&ast.CheckFlagsPartial != 0 {
			return pkg.ReceiverType{}, false
		}
		roots := c.GetRootSymbols(s)
		if len(roots) != 1 || len(roots[0].Declarations()) != 1 {
			return pkg.ReceiverType{}, false
		}
		d := roots[0].Declarations()[0]
		if input.Call && input.Property == "get" && ast.IsCallExpression(recv) && len(recv.Arguments()) == 1 {
			t = lookupResult(c, recv, operand, d, t)
		} else if sourceName(d).Path == "" {
			return pkg.ReceiverType{}, false
		} else if input.Call {
			t = methodResult(c, ast.SkipParentheses(recv), t, input.Property, d)
		} else if ast.IsPropertyAssignment(d) || ast.IsShorthandPropertyAssignment(d) {
			t = c.GetTypeOfPropertyOfType(t, input.Property)
		} else {
			return pkg.ReceiverType{}, false
		}
		if t == nil {
			return pkg.ReceiverType{}, false
		}
	}
	var function pkg.Location
	if input.Call && input.Property == "" {
		sigs := c.GetCallSignatures(t)
		if len(sigs) != 1 || len(sigs[0].TypeParameters()) != 0 || sigs[0].ThisParameter() != nil || !compatibleInvocation(c, ast.SkipParentheses(recv), sigs[0], input.MapCallback) {
			return pkg.ReceiverType{}, false
		}
		fn := sigs[0].Declaration()
		if fn == nil || fn.BodyData() != nil && fn.BodyData().AsteriskToken != nil || ast.IsAsyncFunction(fn) {
			return pkg.ReceiverType{}, false
		}
		src := origins.origin(ctx, c, operand)
		if src.node == nil || src.mixed {
			return pkg.ReceiverType{}, false
		}
		if base, key := MemberOperand(src.node); base != nil {
			// A member signature only proves the receiver of the following
			// operation. Dispatch of this call remains a separate flow fact.
			baseType := readType(c, base)
			if baseType == nil {
				return pkg.ReceiverType{}, false
			}
			sym := c.GetPropertyOfType(baseType, key.Text())
			if sym == nil || sym.Flags()&ast.SymbolFlagsOptional != 0 || conflictingReceiver(c, base) {
				return pkg.ReceiverType{}, false
			}
			member, ok := sourceMember(c, baseType, base, c.GetRootSymbols(sym))
			if !ok {
				return pkg.ReceiverType{}, false
			}
			function = member.Member
		} else if ast.IsFunctionDeclaration(fn) && fn.Body() != nil && fn.Name() != nil && ast.IsIdentifier(src.node) &&
			uniqueValueDeclaration(runtimeTarget(c, c.GetSymbolAtLocation(src.node))) == fn {
			function = sourceName(fn)
		} else if ast.IsFunctionExpressionOrArrowFunction(fn) && src.node == fn && ast.IsVariableDeclaration(fn.Parent) && ast.IsVarConst(fn.Parent) && ast.IsIdentifier(fn.Parent.Name()) {
			function = sourceName(fn.Parent)
		} else if src.node == fn && ast.IsArrowFunction(fn) && ast.IsAssignmentExpression(fn.Parent, true) && fn.Parent.AsBinaryExpression().Right == fn {
			function = sourceToken(fn.AsArrowFunction().EqualsGreaterThanToken)
		}
		if function.Path == "" {
			return pkg.ReceiverType{}, false
		}
		t = c.GetReturnTypeOfSignature(sigs[0])
	}
	if t.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 {
		return pkg.ReceiverType{}, false
	}
	if c.IsNullableType(t) && !ast.IsOptionalChainRoot(recv.Parent) {
		if access == nil || access.narrowed != c.GetNonNullableType(t) {
			return pkg.ReceiverType{}, false
		}
		access.requireAgreement = true
	}
	t = c.GetNonNullableType(t)
	sym := c.GetPropertyOfType(t, name)
	if sym == nil || sym.CheckFlags()&ast.CheckFlagsPartial != 0 {
		return pkg.ReceiverType{}, false
	}
	roots := c.GetRootSymbols(sym)
	var proof pkg.ReceiverType
	var ok bool
	if sym.Flags()&ast.SymbolFlagsOptional != 0 {
		d := optionalDeclaration(sym, roots)
		if access == nil || d == nil {
			return pkg.ReceiverType{}, false
		}
		access.requireAgreement = true
		proof, ok = sourceMemberDeclaration(c, t, operand, d)
	} else {
		proof, ok = sourceMember(c, t, operand, roots)
	}
	if !ok {
		return pkg.ReceiverType{}, false
	}
	if !input.Call || input.Property != "" {
		return origins.factoryProof(ctx, c, operand, proof)
	}
	proof.Function = function
	proof.CalleeEndByte = operand.End()
	return proof, true
}

// +spec=For a reassigned receiver the original signature may belong to
// its previous value. Require the exact zero-argument operation and a
// single concrete implementation on the reaching object.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func methodResult(c *checker.Checker, call *ast.Node, obj *checker.Type, property string, d *ast.Node) *checker.Type {
	if !ast.IsCallExpression(call) || len(call.Arguments()) != 0 || len(call.TypeArguments()) != 0 || !ast.IsMethodDeclaration(d) || d.Body() == nil || ast.IsAsyncFunction(d) || d.BodyData().AsteriskToken != nil {
		return nil
	}
	base, key := MemberOperand(ast.SkipParentheses(call.Expression()))
	if base == nil || key.Text() != property || !ast.IsIdentifier(base) {
		return nil
	}
	decl := uniqueValueDeclaration(c.GetSymbolAtLocation(base))
	if decl == nil || !ast.IsVariableDeclaration(decl) || decl.Type() != nil || ast.IsVarConst(decl) {
		return nil
	}
	method := c.GetTypeOfPropertyOfType(obj, property)
	if method == nil {
		return nil
	}
	sigs := c.GetCallSignatures(method)
	if len(sigs) != 1 || sigs[0].Declaration() != d || len(sigs[0].Parameters()) != 0 || len(sigs[0].TypeParameters()) != 0 || sigs[0].ThisParameter() != nil {
		return nil
	}
	return c.GetReturnTypeOfSignature(sigs[0])
}

// +tmp:text=`v7.1.2 getContainingObjectLiteral misses parentheses around a function property`,until=`the SDK types this in {run:(function(){this.item})}`
// Limit the workaround to uncontextualized literals. An explicit this,
// ThisType, or an outer contextual signature always belongs to the checker.
func literalThis(c *checker.Checker, n *ast.Node) *checker.Type {
	if n.Kind != ast.KindThisKeyword || c.GetTypeAtLocation(n).Flags()&checker.TypeFlagsAny == 0 {
		return nil
	}
	fn := ast.GetThisContainer(n, true, false)
	if fn == nil || !ast.IsFunctionExpression(fn) || ast.GetThisParameter(fn) != nil || !ast.IsParenthesizedExpression(fn.Parent) {
		return nil
	}
	p := ast.WalkUpParenthesizedExpressions(fn.Parent)
	if p == nil || !ast.IsPropertyAssignment(p) || !ast.IsObjectLiteralExpression(p.Parent) || c.GetContextualType(p.Parent, checker.ContextFlagsNone) != nil {
		return nil
	}
	return c.GetTypeAtLocation(p.Parent)
}

// A successful destructuring read has already excluded a nullish container.
// Use the instantiated property of that input, including nested bindings.
func readType(c *checker.Checker, n *ast.Node) *checker.Type {
	if t := literalThis(c, n); t != nil {
		return t
	}
	if ast.IsAccessExpression(n) {
		if base, key := MemberOperand(n); base != nil {
			if t := literalThis(c, base); t != nil {
				return c.GetTypeOfPropertyOfType(t, key.Text())
			}
		}
	}
	if ast.IsIdentifier(n) {
		if s := c.GetSymbolAtLocation(n); s != nil && s.ValueDeclaration() != nil && ast.IsBindingElement(s.ValueDeclaration()) && ast.GetRootDeclaration(s.ValueDeclaration()).End() < n.End() && c.GetTypeAtLocation(n).Flags()&checker.TypeFlagsAny != 0 {
			n = s.ValueDeclaration()
		}
	}
	if !ast.IsBindingElement(n) {
		t := c.GetTypeAtLocation(n)
		if ast.IsCallExpression(n) && recoveredType(c, c.GetNonNullableType(t)) && ast.IsExpressionOfOptionalChainRoot(n) {
			if element := predicateElement(c, n); element != nil {
				return element
			}
		}
		return t
	}
	t := c.GetTypeAtLocation(n.Name())
	if t.Flags()&checker.TypeFlagsAny == 0 || n.Initializer() != nil {
		return t
	}
	base, key := MemberOperand(n)
	if base == nil || ast.IsVariableDeclaration(ast.GetRootDeclaration(n)) && ast.GetRootDeclaration(n).Type() != nil {
		return t
	}
	container := readType(c, base)
	if container == nil {
		return nil
	}
	return c.GetTypeOfPropertyOfType(c.GetNonNullableType(container), key.Text())
}

// An invalid predicate cannot refine a known array element. An
// optional read can still use the ordinary overload when its result
// is precisely the independently typed input element or undefined.
func predicateElement(c *checker.Checker, call *ast.Node) *checker.Type {
	if len(call.Arguments()) != 1 || len(call.TypeArguments()) != 0 {
		return nil
	}
	base, key := MemberOperand(call.Expression())
	if base == nil || !bundledSymbol(c.GetSymbolAtLocation(key)) || conflictingReceiver(c, base) {
		return nil
	}
	element := c.GetElementTypeOfArrayType(c.GetTypeAtLocation(base))
	if element == nil || element.Flags()&checker.TypeFlagsAnyOrUnknown != 0 || c.IsNullableType(element) {
		return nil
	}
	cb := ast.SkipParentheses(call.Arguments()[0])
	if !ast.IsFunctionExpressionOrArrowFunction(cb) || cb.Type() == nil || !ast.IsTypePredicateNode(cb.Type()) {
		return nil
	}
	p := c.GetTypePredicateOfSignature(c.GetSignatureFromDeclaration(cb))
	if p == nil || p.ParameterIndex() != 0 || !recoveredType(c, p.Type()) {
		return nil
	}
	for _, sig := range c.GetCallSignatures(c.GetTypeAtLocation(call.Expression())) {
		if len(sig.TypeParameters()) == 0 && c.GetNonNullableType(c.GetReturnTypeOfSignature(sig)) == element && consistentArguments(c, call, sig) {
			return element
		}
	}
	return nil
}

// +why=A setter consumes its argument without replacing the getter. An
// explicitly declared result shape similarly owns the type of its fields.
func (origins receiverOrigins) declaredRead(ctx context.Context, c *checker.Checker, recv *ast.Node) bool {
	n := ast.SkipParentheses(recv)
	if ast.IsCallExpression(n) {
		n = ast.SkipParentheses(n.Expression())
	}
	base, key := MemberOperand(n)
	if base == nil {
		return false
	}
	s := c.GetSymbolAtLocation(key)
	if s == nil {
		return false
	}
	roots := c.GetRootSymbols(s)
	if len(roots) != 1 {
		return false
	}
	for _, d := range roots[0].Declarations() {
		if ast.IsGetAccessorDeclaration(d) {
			return true
		}
	}
	if ast.IsCallExpression(ast.SkipParentheses(recv)) {
		return false
	}
	origin := origins.origin(ctx, c, base)
	if origin.node == nil || origin.mixed || !ast.IsCallExpression(origin.node) {
		return false
	}
	sig := c.GetResolvedSignature(origin.node)
	if sig == nil || sig.Declaration() == nil || sig.Declaration().Type() == nil || !consistentArguments(c, origin.node, sig) {
		return false
	}
	annotation := sig.Declaration().Type()
	for _, d := range roots[0].Declarations() {
		if ast.IsPropertySignatureDeclaration(d) && d.Parent == annotation {
			return true
		}
	}
	return false
}

// Projection identifies one reaching value in the admitted program. Call
// requests its invocation result when flow has established the actual callee.
type Projection struct {
	Factory        pkg.Location // direct call returning the literal that supplied Operand
	RequirePresent bool
	Operand        pkg.Location
	Call           bool
	MapCallback    bool
	Return         bool
	Property       string
	ArgumentField  string
	ArrayElement   bool
	Spread         bool
}

// +spec=Flow determines which insertions reach the read. Verify the
// numeric operation and the actual library method on each input in
// the same Program. Lookalike methods cannot supply array elements.
// +link=component://docs/compiler/analysis.md#数组元素类型
func arrayInput(c *checker.Checker, read, value *ast.Node, spread bool) bool {
	if !ast.IsElementAccessExpression(read) || c.GetTypeAtLocation(read.AsElementAccessExpression().ArgumentExpression).Flags()&checker.TypeFlagsNumberLike == 0 {
		return false
	}
	t := c.GetTypeAtLocation(read.Expression())
	if !c.IsArrayType(t) && !checker.IsTupleType(t) {
		return false
	}
	p := ast.WalkUpParenthesizedExpressions(value.Parent)
	if p == nil || spread != ast.IsSpreadElement(p) {
		return false
	}
	if spread {
		p = p.Parent
	}
	if ast.IsArrayLiteralExpression(p) {
		return true
	}
	if !ast.IsCallExpression(p) || len(p.TypeArguments()) != 0 {
		return false
	}
	base, key := MemberOperand(ast.SkipParentheses(p.Expression()))
	if base == nil || !ast.IsPushOrUnshiftIdentifier(key) || conflictingReceiver(c, base) || !c.IsArrayType(c.GetTypeAtLocation(base)) {
		return false
	}
	s := c.GetSymbolAtLocation(key)
	if !bundledSymbol(s) {
		return false
	}
	sig := c.GetResolvedSignature(p)
	if sig == nil || sig.Declaration() == nil {
		return false
	}
	for _, d := range s.Declarations() {
		if d == sig.Declaration() {
			return true
		}
	}
	return false
}

func genericResult(c *checker.Checker, call *ast.Node) *checker.Signature {
	if !ast.IsCallExpression(call) || len(call.Arguments()) != 1 || len(call.TypeArguments()) != 0 {
		return nil
	}
	callee := ast.SkipParentheses(call.Expression())
	if !ast.IsIdentifier(callee) || conflictingReceiver(c, callee) {
		return nil
	}
	fn := uniqueValueDeclaration(runtimeTarget(c, c.GetSymbolAtLocation(callee)))
	if fn == nil || !ast.IsFunctionDeclaration(fn) || fn.Body() == nil || ast.IsAsyncFunction(fn) || fn.BodyData().AsteriskToken != nil {
		return nil
	}
	resolved := c.GetResolvedSignature(call)
	if resolved == nil || resolved.Declaration() != fn || resolved.Target() == nil {
		return nil
	}
	sig := resolved.Target()
	if len(sig.TypeParameters()) != 1 || len(sig.Parameters()) != 1 || sig.MinArgumentCount() != 1 || sig.HasRestParameter() || c.GetReturnTypeOfSignature(sig) != sig.TypeParameters()[0] {
		return nil
	}
	return sig
}

// +spec=A field's reaching value constrains a call only when the
// SDK declares exactly one required field of the result parameter T.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func argumentField(c *checker.Checker, call *ast.Node, key string) bool {
	sig := genericResult(c, call)
	if sig == nil || !ast.IsIdentifier(ast.SkipParentheses(call.Arguments()[0])) {
		return false
	}
	obj := c.GetTypeAtPosition(sig, 0)
	if obj.IsUnion() || obj.IsIntersection() || len(c.GetIndexInfosOfType(obj)) != 0 || obj.IsClass() {
		return false
	}
	if obj.ObjectFlags()&checker.ObjectFlagsInterface != 0 && (len(c.GetBaseTypes(obj)) > 0 || incompleteBase(c, obj)) {
		return false
	}
	fields := c.GetPropertiesOfType(obj)
	if len(fields) != 1 || fields[0].Name() != key || fields[0].Flags()&ast.SymbolFlagsOptional != 0 || len(fields[0].Declarations()) != 1 || !ast.IsPropertySignatureDeclaration(fields[0].Declarations()[0]) {
		return false
	}
	return c.GetTypeOfPropertyOfType(obj, key) == sig.TypeParameters()[0]
}

// +spec=Shared flow chooses the reachable returns, including finally.
// Verify that every submitted expression belongs to the particular
// synchronous implementation selected at this call.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func directReturn(c *checker.Checker, call, operand *ast.Node) bool {
	if !ast.IsCallExpression(call) || len(call.Arguments()) != 0 || len(call.TypeArguments()) != 0 {
		return false
	}
	callee := ast.SkipParentheses(call.Expression())
	if !ast.IsIdentifier(callee) || conflictingReceiver(c, callee) {
		return false
	}
	fn := ast.GetContainingFunction(operand)
	parent := ast.WalkUpParenthesizedExpressions(operand.Parent)
	if parent == nil || !ast.IsReturnStatement(parent) || fn == nil || !ast.IsFunctionDeclaration(fn) || fn.Type() != nil || fn.Body() == nil || ast.IsAsyncFunction(fn) || fn.BodyData().AsteriskToken != nil {
		return false
	}
	sig := c.GetResolvedSignature(call)
	return sig != nil && sig.Declaration() == fn && len(fn.Parameters()) == 0 && len(fn.TypeParameters()) == 0 && uniqueValueDeclaration(runtimeTarget(c, c.GetSymbolAtLocation(callee))) == fn
}

func compatibleInvocation(c *checker.Checker, recv *ast.Node, fn *checker.Signature, callback bool) bool {
	if !callback {
		return ast.IsCallExpression(recv) && len(recv.Arguments()) == 0 && len(recv.TypeArguments()) == 0 && len(fn.Parameters()) == 0
	}
	call := mappedRead(c, recv)
	if call == nil || len(fn.Parameters()) > 1 || fn.HasRestParameter() {
		return false
	}
	param := mapperSignature(c, c.GetResolvedSignature(call))
	return param != nil && (len(fn.Parameters()) == 0 || c.IsTypeAssignableTo(c.GetTypeAtPosition(param, 0), c.GetTypeAtPosition(fn, 0)))
}

func mappedRead(c *checker.Checker, recv *ast.Node) *ast.Node {
	if !ast.IsElementAccessExpression(recv) {
		return nil
	}
	key := recv.AsElementAccessExpression().ArgumentExpression
	if c.GetTypeAtLocation(key).Flags()&checker.TypeFlagsNumberLike == 0 {
		return nil
	}
	call := ast.SkipParentheses(recv.Expression())
	if !ast.IsCallExpression(call) || len(call.Arguments()) != 1 || len(call.TypeArguments()) != 0 || ast.IsSpreadElement(call.Arguments()[0]) {
		return nil
	}
	base, selector := MemberOperand(ast.SkipParentheses(call.Expression()))
	if base == nil || !bundledSymbol(c.GetSymbolAtLocation(selector)) || !c.IsArrayType(c.GetTypeAtLocation(base)) || conflictingReceiver(c, base) {
		return nil
	}
	return call
}

// +spec=Concrete callback results may have distinct declarations even
// when inference chooses a single structural type. Check the same T at
// the input and output, and permit one array layer only for flatMap.
// +link=component://docs/compiler/analysis.md#回调返回类型
func callbackResult(c *checker.Checker, recv, result *ast.Node, spread bool) bool {
	fn := ast.GetContainingFunction(result)
	if fn == nil || !ast.IsFunctionExpressionOrArrowFunction(fn) || fn.Type() != nil || ast.IsAsyncFunction(fn) || fn.BodyData().AsteriskToken != nil {
		return false
	}
	parent := ast.WalkUpParenthesizedExpressions(result.Parent)
	for parent != nil && ast.IsConditionalExpression(parent) {
		if ast.SkipParentheses(parent.AsConditionalExpression().Condition) == result {
			return false
		}
		parent = ast.WalkUpParenthesizedExpressions(parent.Parent)
	}
	if parent != fn && (parent == nil || !ast.IsReturnStatement(parent)) {
		return false
	}
	if ast.IsCallExpression(recv) {
		sig := genericResult(c, recv)
		if sig == nil || spread || len(fn.Parameters()) != 0 {
			return false
		}
		list := ast.SkipParentheses(recv.Arguments()[0])
		if !ast.IsArrayLiteralExpression(list) || ast.WalkUpParenthesizedExpressions(fn.Parent) != list {
			return false
		}
		element := c.GetElementTypeOfArrayType(c.GetTypeAtPosition(sig, 0))
		if element == nil {
			return false
		}
		fns := c.GetCallSignatures(element)
		return len(fns) == 1 && len(fns[0].Parameters()) == 0 && len(fns[0].TypeParameters()) == 0 && fns[0].ThisParameter() == nil && c.GetReturnTypeOfSignature(fns[0]) == sig.TypeParameters()[0]
	}
	call := mappedRead(c, recv)
	if call == nil || ast.SkipParentheses(call.Arguments()[0]) != fn {
		return false
	}
	sig := c.GetResolvedSignature(call)
	if mapperSignature(c, sig) != nil {
		return !spread
	}
	if sig == nil || sig.Target() == nil || sig.Declaration() == nil || sig.Declaration().Name() == nil || sig.Declaration().Name().Text() != "flatMap" {
		return false
	}
	target := sig.Target()
	elem := c.GetElementTypeOfArrayType(c.GetReturnTypeOfSignature(target))
	fns := c.GetCallSignatures(c.GetTypeAtPosition(target, 0))
	if elem == nil || !elem.IsTypeParameter() || len(fns) != 1 {
		return false
	}
	ret := c.GetReturnTypeOfSignature(fns[0])
	if !ret.IsUnion() || len(ret.Types()) != 2 {
		return false
	}
	a, b := ret.Types()[0], ret.Types()[1]
	return (a == elem && c.GetElementTypeOfArrayType(b) == elem || b == elem && c.GetElementTypeOfArrayType(a) == elem) && spread == c.IsArrayType(c.GetTypeAtLocation(result))
}

func mapperSignature(c *checker.Checker, resolved *checker.Signature) *checker.Signature {
	if resolved == nil || resolved.Target() == nil {
		return nil
	}
	sig := resolved.Target()
	element := c.GetElementTypeOfArrayType(c.GetReturnTypeOfSignature(sig))
	if element == nil || !element.IsTypeParameter() {
		return nil
	}
	params := c.GetCallSignatures(c.GetTypeAtPosition(sig, 0))
	if len(params) != 1 || c.GetReturnTypeOfSignature(params[0]) != element {
		return nil
	}
	return params[0]
}

// MemberEvidence separates navigation from the values reaching a use.
// PropertyOrigins alone never select a callable. A projection pairs each
// input with one operand proof and can also identify a shared declaration.
// +link=component://docs/frontend/typescript.md#被调用成员的声明
type MemberEvidence struct {
	PropertyOrigins []pkg.ReceiverType
	Operands        []pkg.ReceiverType
	Declaration     pkg.Location
}

// Queries holds inputs used only while constructing and querying an SDK program.
type Queries struct {
	// SourceRoots restricts script globals while imported sources remain available.
	SourceRoots     []string
	Names           map[pkg.Location]NameUse
	SignatureFiles  map[string]bool
	ExternalImports map[pkg.Location]bool
	ReceiverSlots   map[string]map[int]bool
	summaries       summaryImports
	Charge          func(int) error
	InlineReturns   func(pkg.Location) ([]ir.Span, error)
}

var _ resource.Resource = (*Queries)(nil)

func (q *Queries) Release() {
	*q = Queries{}
}

// Batch retains detached evidence and the operands needed for lowering.
// A missing projection uses the original receiver. An empty slice rules it out.
type Batch struct {
	Queries Queries

	ExternalNames []int
	SummaryTypes  map[string]map[string]string
	Arrays        map[pkg.MemberSite]CheckedValue
	declarations  map[ir.ExpressionKey]declarationInputs
	PropertyUses  map[pkg.MemberSite]pkg.RelationKind
	Missing       map[pkg.MemberSite]MissingMember
	Expressions   map[pkg.Location]Expression
	// DynamicReceivers keeps fallback evidence separate from resolved targets.
	DynamicReceivers []pkg.MemberSite

	Properties  map[pkg.MemberSite]PropertyProof
	Projections map[pkg.MemberSite][]Projection
	Evidence    map[pkg.MemberSite]MemberEvidence
}
