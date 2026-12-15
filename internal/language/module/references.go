package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
)

func (v *valueResolver) bindReference(f analysis.Facts, r analysis.Reference) (analysis.ReferenceBinding, error) {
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
		if f.Values != nil {
			if recv, ok := f.Values.Receivers[r.Span]; ok {
				t, err := v.types.TypeOf(v.ctx, analysis.ExpressionKey{Path: f.Path, Span: recv}, v.infer)
				if err != nil {
					return analysis.ReferenceBinding{}, err
				}
				if len(t) == 1 {
					targets, err := v.fields(t[0], r.Name)
					return analysis.ReferenceBinding{Targets: targets, Basis: "typed_member", Reason: "member_not_bound"}, err
				}
			}
		}
		return analysis.ReferenceBinding{Reason: "receiver_type_unknown"}, nil
	}
	return analysis.ReferenceBinding{Reason: "name_not_bound"}, nil
}

func resolveReferences(ctx context.Context, result *analysis.Resolution, files map[string]analysis.Facts, names []string, methods *methodIndex, limit int) error {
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
			if err := result.Bind(name, i, b, limit); err != nil {
				return err
			}
		}
	}
	return nil
}
