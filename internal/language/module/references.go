package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
)

type referenceBinding struct {
	targets []bindingTarget
	basis   string
	reason  string
}

func (v *valueResolver) bindReference(f analysis.Facts, r analysis.Reference) (referenceBinding, error) {
	refs, confidence := lexicalReferenceTargets(f, r)
	if len(refs) > 0 {
		result := referenceBinding{basis: "lexical_binding"}
		for _, ref := range refs {
			result.targets = append(result.targets, bindingTarget{Ref: ref, Confidence: confidence})
		}
		return result, nil
	}
	if r.BindingState() == analysis.NotApplicable {
		targets, state, err := v.useTargets(f, r.Name, r.Receiver, r.Span)
		if err != nil || state != analysis.NotApplicable {
			return referenceBinding{targets: targets, basis: "imported_binding", reason: "import_target_unknown"}, err
		}
	}
	if r.Receiver != "" || r.Member {
		if f.Values != nil {
			if recv, ok := f.Values.Receivers[r.Span]; ok {
				t, err := v.resolve(valueSite{f.Path, recv})
				if err != nil {
					return referenceBinding{}, err
				}
				if len(t.declarations) > 0 {
					targets, err := v.fields(t, r.Name)
					return referenceBinding{targets: targets, basis: "typed_member", reason: "member_not_bound"}, err
				}
			}
		}
		return referenceBinding{reason: "receiver_type_unknown"}, nil
	}
	return referenceBinding{reason: "name_not_bound"}, nil
}

func resolveReferences(ctx context.Context, files map[string]analysis.Facts, names []string, methods *methodIndex, limit int) ([]Edge, []Issue, error) {
	var edges []Edge
	var issues []Issue
	resolver := valueResolver{moduleBinder{ctx, files, limit, methods.namespaces}, methods.shared, map[valueSite]valueType{}}
	for _, name := range names {
		f := files[name]
		for r := range f.CandidateReferences {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			resolver.limit = limit - len(edges)
			binding, err := resolver.bindReference(f, r)
			if err != nil {
				return nil, nil, err
			}
			if len(binding.targets) > resolver.limit {
				return nil, nil, ErrEdgeLimit
			}
			for _, target := range binding.targets {
				edges = append(edges, Edge{Source: analysis.SourceRef(name, r.Owner), Target: target.Ref, Kind: r.UseKind(), Confidence: target.Confidence, Basis: binding.basis, Path: name, Span: r.Span})
			}
			if len(binding.targets) == 0 {
				issues = append(issues, Issue{Path: name, Code: "unresolved_reference", Reference: r.Name, Relation: string(r.UseKind()), Span: r.Span, Reason: binding.reason})
			}
		}
	}
	return edges, issues, nil
}
