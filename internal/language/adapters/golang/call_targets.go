package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func resolveCallTargets(ctx context.Context, f semantic.Facts, call semantic.Call, files map[string]semantic.Facts, methods *methodIndex, limit int) ([]semantic.TargetProof, error) {
	var proofs []semantic.TargetProof

	type proofKey struct {
		Target     Ref
		Basis      string
		Confidence semantic.Confidence
	}
	seen := map[proofKey]bool{}
	add := func(target Ref, basis string, confidence semantic.Confidence) error {
		proof := proofKey{target, basis, confidence}
		if seen[proof] {
			return nil
		}
		if len(proofs) >= limit {
			return ErrEdgeLimit
		}
		seen[proof] = true
		proofs = append(proofs, semantic.TargetProof{Target: target, Confidence: confidence, Basis: basis})
		return nil
	}
	// A typed selector uses the same lookup for calls, method values and
	// result propagation. Failed selection must not fall back to a namesake.
	var fallback []CallTarget
	bindMethod := func(selector methodSelector) error {
		members, known, err := goMembers(ctx, f, selector.name, selector.receivers, files, methods, limit)
		if err != nil {
			return err
		}
		if !known && selector.allowName {
			fallback = append(fallback, CallTarget{Name: selector.name, Kind: "method", Basis: "method_name"})
		}
		for _, m := range members {
			if files[m.Path].Declarations[m.Declaration].Kind != "method" {
				continue
			}
			basis := "receiver_type"
			if m.inherited {
				basis = "inherited_method"
			}
			if err := add(m.Ref, basis, semantic.Constrained); err != nil {
				return err
			}
		}
		return nil
	}
	for _, selector := range usage(call.Extension).Methods {
		if err := bindMethod(selector); err != nil {
			return nil, err
		}
	}
	for _, hint := range append(fallback, call.Targets...) {
		if hint.Kind == "method" && hint.ReceiverType != "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		confidence := semantic.Constrained
		if hint.Kind == "method" {
			confidence = semantic.Speculative
		}

		paths := methods.namespaces.ScopeFiles(f)
		if hint.Module != "" {
			paths = methods.namespaces.importedFiles(f)[hint.Module]
			if len(paths) == 0 {
				// A same-package type expression is syntactically indistinguishable
				// from an imported function until the package namespace is available.
				if err := bindMethod(methodSelector{name: hint.Name, receivers: []*GoType{{Name: hint.Module}}}); err != nil {
					return nil, err
				}
				continue
			}
			if !exported(hint.Name) {
				continue
			}
		}
		for _, name := range paths {
			for i, d := range files[name].Declarations {
				if d.Name != hint.Name || d.Kind != hint.Kind || d.Kind == "function" && d.Parent != -1 {
					continue
				}
				if err := add(semantic.SourceRef(name, i), hint.Basis, confidence); err != nil {
					return nil, err
				}
			}
		}
	}
	return proofs, nil
}
