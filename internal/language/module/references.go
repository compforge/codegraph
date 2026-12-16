package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func (v *valueResolver) bindReference(f semantic.Facts, r semantic.Reference) (semantic.ReferenceBinding, error) {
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
		matches, known, err := v.receiverMembers(f, r.Span, r.Name)
		if err != nil {
			return semantic.ReferenceBinding{}, err
		}
		if known {
			targets := v.memberBindings(matches, r.Kind)
			b := semantic.ReferenceBinding{Targets: targets, Basis: "typed_member", Reason: "member_not_bound"}
			if r.Kind == semantic.CallTargetUse {
				b.Members = matches
			}
			return b, nil
		}
		return semantic.ReferenceBinding{Reason: "receiver_type_unknown"}, nil
	}
	return semantic.ReferenceBinding{Reason: "name_not_bound"}, nil
}

func resolveReferences(ctx context.Context, result *semantic.Graph, files map[string]semantic.Facts, names []string, methods *methodIndex, limit int) error {
	resolver := valueResolver{moduleBinder{ctx, files, limit, methods.namespaces}, methods.shared, methods.read}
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
