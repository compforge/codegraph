package binding

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// CallRules supplies facts on demand. A deferred call is retained by the
// adapter until it has checked the writes that may replace its target.
type CallRules struct {
	Lookup   func(ir.CallOperand) (ir.DirectCall, error)
	Hints    func(ir.CallOperand, *CallHints) error
	Callable func(ir.CallOperand) (ir.CallableBinding, error)
	Unbound  func(ir.CallOperand) ir.UnboundCallee
	Defer    func(ir.CallOperand, ir.CallLookup, *ir.CallSite, []ir.UseBinding) (bool, error)
}

// ResolveCalls only visits classified applications. Preserve the lexical
// binding for navigation even when another declaration provides the body.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func ResolveCalls(ctx context.Context, g *ir.Graph, paths []string, limit int, rules CallRules) error {
	var hints CallHints
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		for site := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			q := ir.CallOperand{Path: path, Call: &f.Calls[site.Ordinal], Owner: site.Owner, Callee: site.Callee}
			call, err := rules.Lookup(q)
			if err != nil {
				return err
			}
			if call.Lookup == ir.CallDisallowed {
				site.Gap = "dynamic_call"
				continue
			}
			proofs, err := rules.targets(q, call, &hints, g.Remaining(limit))
			if err != nil {
				return err
			}
			if len(proofs) == 0 {
				switch rules.Unbound(q) {
				case ir.DynamicCallee:
					site.Gap = "dynamic_call"
				case ir.BuiltinCallee:
					site.Origin = pkg.OriginBuiltin
				case ir.PossibleBuiltin:
					// Missing type information does not disprove a builtin.
				case ir.UnknownCallee:
					site.Gap = "unresolved_call"
				}
				continue
			}
			if rules.Defer != nil {
				pending, err := rules.Defer(q, call.Lookup, site, proofs)
				if err != nil {
					return err
				}
				if pending {
					continue
				}
			}
			if err := g.BindCall(site, limit, proofs...); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// +spec=A known member selection is authoritative even when empty. Only
// its own stored value can supply a missing implementation. Other hints
// precede value flow, which may charge work even if it finds no target.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func (r CallRules) targets(q ir.CallOperand, call ir.DirectCall, hints *CallHints, limit int) ([]ir.UseBinding, error) {
	if call.Lookup == ir.SelectedMember {
		if len(call.Methods) == 0 {
			return call.Stored.Proofs(), nil
		}
		proofs := make([]ir.UseBinding, 0, len(call.Methods))
		for _, m := range call.Methods {
			proofs = append(proofs, methodProof(m, "receiver_binding", ir.Constrained))
		}
		return proofs, nil
	}
	*hints = CallHints{limit: limit}
	if err := r.Hints(q, hints); err != nil {
		return nil, err
	}
	proofs := hints.proofs
	if call.Lookup == ir.HintsOnly || call.Lookup == ir.CallableFallback && len(proofs) > 0 {
		return proofs, nil
	}
	value, err := r.Callable(q)
	if err != nil {
		return nil, err
	}
	if len(proofs) == 0 {
		return value.Proofs(), nil
	}
	return append(proofs, value.Proofs()...), nil
}

// CallHints collects one application's lookups in discovery order. Only
// distinct proofs consume lookup capacity. BindCall charges retained evidence.
type CallHints struct {
	limit  int
	proofs []ir.UseBinding
	seen   map[ir.UseBinding]bool
}

func (h *CallHints) Remaining() int { return h.limit - len(h.proofs) }

func (h *CallHints) Add(target ir.MethodTarget, basis string, ceiling ir.Confidence) error {
	proof := methodProof(target, basis, ceiling)
	if len(h.proofs) > 0 {
		if h.proofs[0] == proof {
			return nil
		}
		if h.seen == nil {
			h.seen = make(map[ir.UseBinding]bool)
		}
		if h.seen[proof] {
			return nil
		}
	}
	if h.Remaining() <= 0 {
		return ir.ErrEdgeLimit
	}
	if h.seen != nil {
		h.seen[proof] = true
	}
	h.proofs = append(h.proofs, proof)
	return nil
}

func methodProof(target ir.MethodTarget, basis string, ceiling ir.Confidence) ir.UseBinding {
	// Promotion describes the selection, not a later call through a variable.
	if target.Inherited && basis != "callable_binding" {
		basis = "inherited_method"
	}
	return ir.UseBinding{Target: target.Ref, Confidence: ceiling.Weaker(target.Confidence), Basis: basis}
}
