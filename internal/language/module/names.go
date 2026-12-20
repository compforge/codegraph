package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (v moduleBinder) bindName(f ir.Facts, r ir.Reference) (ir.ReferenceBinding, error) {
	if _, ok := f.Lexical.InlineImport(r.Span); ok {
		targets, _, err := v.useImportTargets(f, r.Name, "", r.Span, allDeclarations)
		return ir.ReferenceBinding{Targets: targets, Basis: "imported_binding", Reason: "import_target_unknown"}, err
	}
	refs, confidence := v.lexicalReferenceTargets(f, r)
	if len(refs) > 0 {
		result := ir.ReferenceBinding{Basis: "lexical_binding"}
		for _, ref := range refs {
			result.Targets = append(result.Targets, bindingTarget{Ref: ref, Confidence: confidence})
		}
		return result, nil
	}
	if _, state := f.Local(r); state == ir.NotApplicable {
		space := valueDeclarations
		switch {
		case r.TypeQuery:
			space = queriedValues
		case r.TypeQualifier:
			space = namespaceDeclarations
		case r.UseKind() == pkg.UsesType:
			space = typeDeclarations
		}
		targets, state, err := v.useImportTargets(f, r.Name, r.Receiver, r.Span, space)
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
// +link=component://docs/languages.md#可见性与类型关系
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
	result.Targets = ir.ConstrainAmbiguous(result.Targets)
	return result, nil
}

func (r Rules) names(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	binder := moduleBinder{ctx, g.Scope.Files, limit, &NamespaceIndex{g.Index, r.Policy}}
	for _, path := range paths {
		f := g.Scope.Files[path]
		var enums map[ir.Span]bindingTarget
		for i, ref := range g.Plan.CandidateReferences(f) {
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
				b, err = binder.bindName(f, ref)
			}
			if err != nil {
				return err
			}
			if ref.TypeQualifier && len(b.Targets) > 0 {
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
		}
		if f.Values != nil || len(g.Flow[path].Operands) > 0 {
			if err := binder.bindOperands(g, f, limit); err != nil {
				return err
			}
		}
		// Some calls have no expression result to type, including module
		// qualifiers. Complete their operand bindings from this phase's references.
		for call := range f.CandidateCalls {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := ir.SourceLocation{Path: path, Span: call.NameSpan}
			if _, ok := g.Names[at]; ok || call.Blocked || call.CalleeExpression.End != 0 {
				continue
			}
			var targets []bindingTarget
			if ref := g.CalleeAt(path, call.NameSpan); ref != nil && (ref.Basis == "lexical_binding" || ref.Basis == "imported_binding") {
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

func (binder moduleBinder) bindOperands(g *ir.Graph, f ir.Facts, limit int) error {
	// Expression operands include private lexical sites that have no
	// publishable reference. Type-only imports cannot supply a value.
	record := func(site ir.Span, expr ir.ValueExpr) error {
		if err := binder.ctx.Err(); err != nil {
			return err
		}
		at := ir.SourceLocation{Path: f.Path, Span: site}
		if _, exists := g.Names[at]; exists {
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
			lookup := site
			if _, guard := g.Flow[f.Path].Operands[site]; guard {
				lookup = expr.Input
			}
			b, err = binder.resolveName(f, expr.Name, expr.Qualifier, lookup, valueDeclarations)
		}
		if err != nil {
			return err
		}
		return g.BindName(at, b, limit)
	}
	for span, expr := range g.Flow[f.Path].Operands {
		if expr.Op == ir.IntrinsicValue {
			continue
		}
		if err := record(span, expr); err != nil {
			return err
		}
	}
	if f.Values == nil {
		return nil
	}
	for span, expr := range f.Values.Values {
		switch expr.Op {
		case ir.CallResult, ir.ConstructedType:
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

// +spec=Only an unambiguous enum member with a literal initializer
// contributes a tag. Distinct constants can share the same runtime value.
// +link=component://docs/languages.md#联合类型的条件收窄
func (v moduleBinder) enumLiteral(f ir.Facts, qualifier, name string, at ir.Span, space lookupSpace) (*ir.Literal, error) {
	b, err := v.resolveName(f, qualifier, "", at, space)
	if err != nil || len(b.Targets) != 1 {
		return nil, err
	}
	owner := b.Targets[0]
	if !owner.IsDeclaration() || v.files[owner.Path].Declarations[owner.Declaration].Kind != "enum" {
		return nil, nil
	}
	member, err := v.enumMember(owner, name)
	if err != nil || len(member.Targets) != 1 {
		return nil, err
	}
	ref := member.Targets[0]
	file := v.files[ref.Path]
	if file.Values == nil {
		return nil, nil
	}
	return file.Values.Values[file.Declarations[ref.Declaration].NameSpan].Literal, nil
}

// +spec=An unresolved label could be a getter mutating the selector's
// storage. Resolve all labels together before trusting any dispatch edge.
// +link=component://docs/languages.md#联合类型的条件收窄
func (v moduleBinder) bindTags(f ir.Facts, guard *ir.Guard, tags map[ir.Span]*ir.Literal) error {
	resolve := func(site ir.Span) (*ir.Literal, error) {
		expr := f.Values.Values[site]
		base := f.Values.Values[expr.Input]
		if expr.Op != ir.MemberValue || base.Op != ir.ValueName {
			return nil, nil
		}
		return v.enumLiteral(f, base.Name, expr.Name, expr.Input, valueDeclarations)
	}
	if guard.Dispatch == nil {
		lit, err := resolve(guard.Operand)
		tags[guard.Operand] = lit
		return err
	}
	cases := guard.Dispatch.Cases
	for i, c := range cases {
		if c.Default {
			continue
		}
		if c.Value.Kind != "" {
			tags[c.Site] = &cases[i].Value
			continue
		}
		lit, err := resolve(c.Site)
		if err != nil {
			return err
		}
		if lit == nil {
			for _, arm := range cases {
				tags[arm.Site] = nil
			}
			break
		}
		tags[c.Site] = lit
	}
	return nil
}
