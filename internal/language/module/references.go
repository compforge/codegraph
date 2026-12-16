package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
)

func (v *valueResolver) bindReference(f analysis.Facts, r analysis.Reference) (analysis.ReferenceBinding, error) {
	if item, ok := f.Lexical.InlineImport(r.Span); ok {
		targets, err := v.importTargets(f, f.Imports[item.Import], r.Name, exportSearch{})
		return analysis.ReferenceBinding{Targets: targets, Basis: "imported_binding", Reason: "import_target_unknown"}, err
	}
	refs, confidence := lexicalReferenceTargets(f, r)
	if len(refs) > 0 {
		result := analysis.ReferenceBinding{Basis: "lexical_binding"}
		for _, ref := range refs {
			result.Targets = append(result.Targets, bindingTarget{Ref: ref, Confidence: confidence})
		}
		return result, nil
	}
	if _, state := f.Local(r); state == analysis.NotApplicable {
		targets, state, err := v.useTargets(f, r.Name, r.Receiver, r.Span)
		if err != nil || state != analysis.NotApplicable {
			return analysis.ReferenceBinding{Targets: targets, Basis: "imported_binding", Reason: "import_target_unknown"}, err
		}
	}
	if r.Receiver != "" || r.Member {
		matches, known, err := v.receiverMembers(f, r.Span, r.Name)
		if err != nil {
			return analysis.ReferenceBinding{}, err
		}
		if known {
			targets := v.memberBindings(matches, r.Kind)
			b := analysis.ReferenceBinding{Targets: targets, Basis: "typed_member", Reason: "member_not_bound"}
			if r.Kind == analysis.CallTargetUse {
				b.Members = matches
			}
			return b, nil
		}
		return analysis.ReferenceBinding{Reason: "receiver_type_unknown"}, nil
	}
	return analysis.ReferenceBinding{Reason: "name_not_bound"}, nil
}

func resolveReferences(ctx context.Context, result *analysis.SemanticGraph, files map[string]analysis.Facts, names []string, methods *methodIndex, limit int) error {
	resolver := valueResolver{moduleBinder{ctx, files, limit, methods.namespaces}, methods.shared, result.Types}
	for _, name := range names {
		f := files[name]
		for i, r := range f.CandidateReferences {
			if err := ctx.Err(); err != nil {
				return err
			}
			resolver.limit = result.Remaining(limit)
			b, err := resolver.bindReference(f, r)
			if err != nil {
				return err
			}
			if err := result.Bind(f, i, b, limit); err != nil {
				return err
			}
		}
	}
	return nil
}
