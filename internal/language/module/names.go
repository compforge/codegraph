package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func (v moduleBinder) bindName(f semantic.Facts, r semantic.Reference) (semantic.ReferenceBinding, error) {
	if item, ok := f.Lexical.InlineImport(r.Span); ok {
		targets, err := v.importTargets(f, f.Imports[item.Import], r.Name, exportSearch{})
		return semantic.ReferenceBinding{Targets: targets, Basis: "imported_binding", Reason: "import_target_unknown"}, err
	}
	refs, confidence := lexicalReferenceTargets(f, r)
	if len(refs) > 0 {
		result := semantic.ReferenceBinding{Basis: "lexical_binding"}
		for _, ref := range refs {
			result.Targets = append(result.Targets, bindingTarget{Ref: ref, Confidence: confidence})
		}
		return result, nil
	}
	if _, state := f.Local(r); state == semantic.NotApplicable {
		targets, state, err := v.useTargets(f, r.Name, r.Receiver, r.Span)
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
		for i, ref := range f.CandidateReferences {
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
		if f.Values == nil {
			continue
		}
		// Expression operands include private lexical sites that have no
		// publishable reference. Type-only imports cannot supply a value.
		record := func(site semantic.Span, expr semantic.ValueExpr) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := semantic.SourceLocation{Path: path, Span: site}
			if _, exists := g.Names[at]; exists {
				return nil
			}
			b, err := binder.resolveName(f, expr.Name, expr.Qualifier, site, exportSearch{valuesOnly: true})
			if err != nil {
				return err
			}
			return g.BindName(at, b, limit)
		}
		for span, expr := range f.Values.Values {
			switch expr.Op {
			case semantic.CallResult, semantic.ConstructedType:
				span = expr.Input
			case semantic.ValueName:
			default:
				continue
			}
			if err := record(span, expr); err != nil {
				return err
			}
		}
		for _, hint := range f.Values.Callbacks {
			if hint.Callee.Op != 0 {
				if err := record(hint.Callee.Input, hint.Callee); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func (v moduleBinder) resolveName(f semantic.Facts, name, qualifier string, at semantic.Span, search exportSearch) (semantic.NameBinding, error) {
	local := name
	if qualifier != "" {
		local = qualifier
	}
	bs := f.Lexical.Lookup(local, at)
	if len(bs) == 1 && bs[0].Kind == "import" {
		targets, _, err := v.useImportTargets(f, name, qualifier, at, bs[0].Span, search)
		return semantic.NameBinding{Targets: targets}, err
	}
	var b semantic.NameBinding
	if qualifier != "" {
		return b, nil
	}
	if len(bs) == 1 {
		b.Local = bs[0].NameSite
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
