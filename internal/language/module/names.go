package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

func (v moduleBinder) bindName(f semantic.Facts, r semantic.Reference) (semantic.ReferenceBinding, error) {
	if _, ok := f.Lexical.InlineImport(r.Span); ok {
		targets, _, err := v.useImportTargets(f, r.Name, "", r.Span, allDeclarations)
		return semantic.ReferenceBinding{Targets: targets, Basis: "imported_binding", Reason: "import_target_unknown"}, err
	}
	refs, confidence := v.lexicalReferenceTargets(f, r)
	if len(refs) > 0 {
		result := semantic.ReferenceBinding{Basis: "lexical_binding"}
		for _, ref := range refs {
			result.Targets = append(result.Targets, bindingTarget{Ref: ref, Confidence: confidence})
		}
		return result, nil
	}
	if _, state := f.Local(r); state == semantic.NotApplicable {
		space := valueDeclarations
		if r.UseKind() == pkg.UsesType {
			space = typeDeclarations
			if r.TypeQuery {
				space = queriedValues
			}
		}
		targets, state, err := v.useImportTargets(f, r.Name, r.Receiver, r.Span, space)
		if err != nil || state != semantic.NotApplicable {
			return semantic.ReferenceBinding{Targets: targets, Basis: "imported_binding", Reason: "import_target_unknown"}, err
		}
	}

	if r.Receiver != "" || r.Member {
		return semantic.ReferenceBinding{}, nil // requires a receiver
	}
	return semantic.ReferenceBinding{Reason: "name_not_bound"}, nil
}

func (r Rules) names(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	binder := moduleBinder{ctx, g.Scope.Files, limit, &NamespaceIndex{g.Index, r.Policy}}
	for _, path := range paths {
		f := g.Scope.Files[path]
		for i, ref := range g.Plan.CandidateReferences(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			binder.limit = g.Remaining(limit)
			b, err := binder.bindName(f, ref)
			if err != nil {
				return err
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
			at := semantic.SourceLocation{Path: path, Span: call.NameSpan}
			if _, ok := g.Names[at]; ok || call.Blocked {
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
				if err := g.BindName(at, semantic.NameBinding{Targets: targets}, limit); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func (binder moduleBinder) bindOperands(g *semantic.Graph, f semantic.Facts, limit int) error {
	// Expression operands include private lexical sites that have no
	// publishable reference. Type-only imports cannot supply a value.
	record := func(site semantic.Span, expr semantic.ValueExpr) error {
		if err := binder.ctx.Err(); err != nil {
			return err
		}
		at := semantic.SourceLocation{Path: f.Path, Span: site}
		if _, exists := g.Names[at]; exists {
			return nil
		}
		binder.limit = g.Remaining(limit)
		var b semantic.NameBinding
		var err error
		if expr.Op == semantic.MemberValue {
			// Only a module binding can resolve a selector before inference.
			// Preserve the name token for calls and bind the full operand here.
			if item, ok := f.Lexical.InlineImport(expr.Selector); ok {
				b.Targets, _, err = binder.itemTargets(item.Ref(f.Path), expr.Name, false, valueDeclarations)
			} else if base := f.Values.Values[expr.Input]; base.Op == semantic.ValueName {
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
		if err := record(span, expr); err != nil {
			return err
		}
	}
	if f.Values == nil {
		return nil
	}
	for span, expr := range f.Values.Values {
		switch expr.Op {
		case semantic.CallResult, semantic.ConstructedType:
			span = expr.Input
		case semantic.ValueName, semantic.MemberValue:
		default:
			continue
		}
		if err := record(span, expr); err != nil {
			return err
		}
	}
	return nil
}

func (v moduleBinder) resolveName(f semantic.Facts, name, qualifier string, at semantic.Span, space lookupSpace) (semantic.NameBinding, error) {
	local := name
	if qualifier != "" {
		local = qualifier
	}
	bs := v.namespaces.VisibleBindings(f, local, at, space.meaning())
	if targets, state, err := v.importTargets(f, bs, name, qualifier != "", space); err != nil || state != semantic.NotApplicable {
		return semantic.NameBinding{Targets: targets}, err
	}
	var b semantic.NameBinding
	if qualifier != "" {
		return b, nil
	}
	if len(bs) == 1 {
		b.ValueSite = semantic.SourceLocation{Path: f.Path, Span: bs[0].NameSite}
	}
	for _, decl := range bs {
		if decl.Target < 0 {
			b.Targets = nil
			return b, nil
		}
		b.Targets = append(b.Targets, bindingTarget{Ref: semantic.DeclarationRef(f.Path, decl.Target), Confidence: semantic.Exact})
	}
	return b, nil
}
