package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (v moduleBinder) bindName(f ir.Facts, r ir.Reference, local ir.LexicalMatch) (ir.ReferenceBinding, error) {
	if item, ok := f.Lexical.InlineImport(r.Span); ok {
		// +spec=A runtime import can only read value exports. A type
		// import may also name a declaration erased at runtime.
		// +link=component://docs/compiler/analysis.md#从导入项到使用位置
		ref := item.Ref(f.Path)
		space := valueDeclarations
		if binding := v.namespaces.Nodes[ref].Binding; binding != nil && binding.TypeOnly {
			space = allDeclarations
		}
		targets, _, err := v.itemTargets(ref, r.Name, false, space)
		return ir.ReferenceBinding{Targets: targets, Basis: "imported_binding", Reason: "import_target_unknown"}, err
	}
	if targets := v.lexicalReferenceTargets(f, local); len(targets) > 0 {
		return ir.ReferenceBinding{Basis: "lexical_binding", Targets: targets}, nil
	}
	if local.State == ir.NotApplicable {
		space := valueDeclarations
		switch {
		case r.TypeQuery:
			space = queriedValues
		case r.TypeQualifier:
			space = namespaceDeclarations
		case r.UseKind() == pkg.UsesType:
			space = typeDeclarations
		}
		var targets []bindingTarget
		var state ir.MatchState
		var err error
		if r.Receiver != "" || r.Member {
			targets, state, err = v.useImportTargets(f, r.Name, r.Receiver, r.Span, space)
		} else {
			targets, state, err = v.importTargets(f, local.Bindings, r.Name, false, space)
		}
		if err != nil || state != ir.NotApplicable {
			return ir.ReferenceBinding{Targets: targets, Basis: "imported_binding", Reason: "import_target_unknown"}, err
		}
	}

	if r.Receiver != "" || r.Member {
		return ir.ReferenceBinding{}, nil // requires a receiver
	}
	return ir.ReferenceBinding{Reason: "name_not_bound"}, nil
}

// +spec=A type path can select a constant only from an already bound
// enum declaration. The qualifier's full range distinguishes ns.State
// from a same-named lexical binding or a value expression.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func (v moduleBinder) enumMember(owner bindingTarget, name string) (ir.ReferenceBinding, error) {
	result := ir.ReferenceBinding{Operation: pkg.UsesType, Basis: "typed_member", Reason: "member_not_bound"}
	for _, target := range v.namespaces.Namespace(owner.Ref).Members(name) {
		if target.IsDeclaration() && v.files[target.Path].Declarations[target.Declaration].Kind == "constant" {
			if len(result.Targets) >= v.limit {
				return ir.ReferenceBinding{}, ErrEdgeLimit
			}
			result.Targets = append(result.Targets, bindingTarget{Ref: target, Confidence: owner.Confidence})
		}
	}
	result.Targets = v.namespaces.ConstrainAmbiguous(result.Targets)
	return result, nil
}

func (r Rules) Names(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	binder := moduleBinder{ctx: ctx, files: g.Scope.Files, limit: limit, namespaces: &NamespaceIndex{g, r.Policy}}
	for _, path := range paths {
		f := g.Scope.Files[path]
		var enums map[ir.Span]bindingTarget
		for i, local := range g.Scope.Resolution.CandidateReferences(f, g.Plan) {
			ref := f.References[i]
			if err := ctx.Err(); err != nil {
				return err
			}
			binder.limit = g.Remaining(limit)
			var b ir.ReferenceBinding
			var err error
			receiver := f.MemberReceivers[ref.Span]
			if owner, ok := enums[receiver]; ok && (ref.TypeQuery || ref.UseKind() == pkg.UsesType) {
				b, err = binder.enumMember(owner, ref.Name)
			} else {
				if len(local.Bindings) > 0 {
					local.Bindings = g.ReachingBindings(f, ref.Name, ref.Span, local.Bindings)
				}
				b, err = binder.bindName(f, ref, local)
			}
			if err != nil {
				return err
			}
			// A type query selects a value through type-only import paths.
			// Local queries retain their lexical read at the value declaration.
			if (ref.TypeQualifier || ref.TypeQuery && b.Basis == "imported_binding") && len(b.Targets) > 0 {
				b.Operation = pkg.UsesType
			}
			if (ref.TypeQualifier || ref.TypeQuery) && len(b.Targets) == 1 {
				target := b.Targets[0]
				if target.IsDeclaration() && binder.files[target.Path].Declarations[target.Declaration].Kind == "enum" {
					at := ref.Span
					if receiver.End != 0 {
						at.Start = receiver.Start
					}
					if enums == nil {
						enums = map[ir.Span]bindingTarget{}
					}
					enums[at] = target
				}
			}
			if b.Basis == "" && b.Reason == "" {
				g.DeferSelector(path, i)
				continue
			}
			if err := g.Bind(f, i, b, limit); err != nil {
				return err
			}
			if err := bindReferenceOperand(g, f, ref, local, b, limit); err != nil {
				return err
			}
		}
		if f.Values != nil || len(g.Preparation.GuardFlows[path].Operands) > 0 {
			if err := binder.bindOperands(g, f, limit); err != nil {
				return err
			}
		}
		// Some calls have no expression result to type, including module
		// qualifiers. Complete their operand bindings from this phase's references.
		for call := range g.Scope.Resolution.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := ir.SourceLocation{Path: path, Span: call.NameSpan}
			if _, ok := g.Resolution.Names.Lookup(at); ok || call.Blocked || call.CalleeExpression.End != 0 {
				continue
			}
			var targets []bindingTarget
			if ref := g.CalleeBinding(path, call); ref != nil && (ref.Basis == "lexical_binding" || ref.Basis == "imported_binding") {
				targets = ref.Targets
			} else if call.Imported {
				binder.limit = g.Remaining(limit)
				var err error
				targets, _, err = binder.useImportTargets(f, call.Name, call.Receiver, call.NameSpan, valueDeclarations)
				if err != nil {
					return err
				}
			}
			if len(targets) > 0 {
				if err := g.BindName(at, ir.NameBinding{Targets: targets}, limit); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

// +spec=A bare value read and its reference can share one target slice.
// A guard reads at its own input and a type query can see type-only imports.
// +link=component://docs/compiler/analysis.md#从导入项到使用位置
func bindReferenceOperand(g *ir.Graph, f ir.Facts, ref ir.Reference, local ir.LexicalMatch, b ir.ReferenceBinding, limit int) error {
	if f.Values == nil || len(local.Bindings) != 1 || len(b.Targets) == 0 || ref.TypeQuery || ref.Space() != ir.ValueSpace {
		return nil
	}
	expr := f.Values.Values[ref.Span]
	if expr.Op != ir.ValueName || expr.Name != ref.Name || expr.Qualifier != "" || g.Plan.DemandDriven && expr.LocalScalar {
		return nil
	}
	if _, guard := g.Preparation.GuardFlows[f.Path].Operands[ref.Span]; guard {
		return nil
	}
	at := ir.SourceLocation{Path: f.Path, Span: ref.Span}
	if _, exists := g.Resolution.Names.Lookup(at); exists {
		return nil
	}
	if err := g.Values.Charge(1); err != nil {
		return err
	}
	decl := local.Bindings[0]
	if decl.BeforeInitialization(f.Lexical, ref.Span) {
		return g.BindName(at, ir.NameBinding{}, limit)
	}
	operand := ir.NameBinding{Targets: b.Targets}
	if decl.Kind != "import" {
		operand.ValueSite = ir.SourceLocation{Path: f.Path, Span: decl.NameSite}
	}
	return g.BindName(at, operand, limit)
}

func (binder moduleBinder) bindOperands(g *ir.Graph, f ir.Facts, limit int) error {
	// Expression operands include private lexical sites that have no
	// publishable reference. Type-only imports cannot supply a value.
	record := func(site ir.Span, expr ir.ValueExpr) error {
		if err := binder.ctx.Err(); err != nil {
			return err
		}
		at := ir.SourceLocation{Path: f.Path, Span: site}
		if _, exists := g.Resolution.Names.Lookup(at); exists {
			return nil
		}
		if g.Plan.DemandDriven && expr.LocalScalar {
			return nil
		}
		binder.limit = g.Remaining(limit)
		var b ir.NameBinding
		var err error
		if expr.Op == ir.MemberValue {
			// Only a module binding can resolve a selector before inference.
			// Preserve the name token for calls and bind the full operand here.
			if item, ok := f.Lexical.InlineImport(expr.Selector); ok {
				b.Targets, _, err = binder.itemTargets(item.Ref(f.Path), expr.Name, false, valueDeclarations)
			} else if base := f.Values.Values[expr.Input]; base.Op == ir.ValueName {
				b, err = binder.resolveName(f, expr.Name, base.Name, expr.Input, valueDeclarations)
			}
			if len(b.Targets) == 0 {
				return err
			}
		} else {
			// A constructor and its callee can share the same source token.
			// Charge the lookup once whichever operand is visited first.
			if err := g.Values.Charge(1); err != nil {
				return err
			}
			lookup := site
			if _, guard := g.Preparation.GuardFlows[f.Path].Operands[site]; guard {
				lookup = expr.Input
			}
			b, err = binder.resolveName(f, expr.Name, expr.Qualifier, lookup, valueDeclarations)
		}
		if err != nil {
			return err
		}
		return g.BindName(at, b, limit)
	}
	for span, expr := range g.Preparation.GuardFlows[f.Path].Operands {
		if err := record(span, expr); err != nil {
			return err
		}
	}
	if f.Values == nil {
		return nil
	}
	for span, expr := range f.Values.Values {
		switch expr.Op {
		case ir.CallResult:
			if expr.Name == "" {
				continue
			} // The callee can itself be a call expression.
			span = expr.Input
		case ir.ValueName, ir.MemberValue:
		default:
			continue
		}
		if err := record(span, expr); err != nil {
			return err
		}
	}
	return nil
}

func (v moduleBinder) resolveName(f ir.Facts, name, qualifier string, at ir.Span, space lookupSpace) (ir.NameBinding, error) {
	local := name
	if qualifier != "" {
		local = qualifier
	}
	bs := v.namespaces.VisibleBindings(f, local, at, space.meaning().Root(qualifier))
	if space == valueDeclarations && len(bs) == 1 && bs[0].BeforeInitialization(f.Lexical, at) {
		return ir.NameBinding{}, nil
	}
	if targets, state, err := v.importTargets(f, bs, name, qualifier != "", space); err != nil || state != ir.NotApplicable {
		return ir.NameBinding{Targets: targets}, err
	}
	var b ir.NameBinding
	if qualifier != "" {
		return b, nil
	}
	if len(bs) == 1 {
		b.ValueSite = ir.SourceLocation{Path: f.Path, Span: bs[0].NameSite}
	}
	for _, decl := range bs {
		if decl.Target < 0 {
			b.Targets = nil
			return b, nil
		}
		b.Targets = append(b.Targets, bindingTarget{Ref: ir.DeclarationRef(f.Path, decl.Target), Confidence: ir.Exact})
	}
	return b, nil
}
