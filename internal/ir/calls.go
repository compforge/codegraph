package ir

import (
	"iter"
)

// CallSite records one application after semantic classification. The callee
// can bind to an interface while dispatch contributes additional targets.
type CallSite struct {
	Ordinal, Owner int
	Callee         *ReferenceBinding
	Targets        []UseBinding
	Gap            string
}

// CalleeAt exposes the name binding before applications are classified.
func (g *Graph) CalleeAt(path string, at Span) *ReferenceBinding {
	if i, ok := g.callees[SourceLocation{Path: path, Span: at}]; ok {
		return &g.Bindings[i]
	}
	return nil
}

func (g *Graph) CandidateCalls(f Facts) iter.Seq2[*CallSite, Call] {
	return func(yield func(*CallSite, Call) bool) {
		for i := range g.Calls[f.Path] {
			site := &g.Calls[f.Path][i]
			c := f.Calls[site.Ordinal]
			if (f.External == nil || !f.External.Call(c)) && !yield(site, c) {
				return
			}
		}
	}
}

func (g *Graph) BindCall(site *CallSite, limit int, proofs ...UseBinding) error {
	if len(proofs) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	g.proofs += len(proofs)
	for _, proof := range proofs {
		proof.Roles = RoleCall
		site.Targets = append(site.Targets, proof)
	}
	return nil
}

// ArgumentBinding connects a positional argument to one declared parameter.
// Both contextual typing and dispatch can use it once the callee is known.
type ArgumentBinding struct {
	Site   SourceLocation
	Callee Ref
	Slot   int
}

func (b ArgumentBinding) Parameter(g *Graph) Type {
	params := g.Signatures[b.Callee].Parameters
	if b.Slot < 0 || b.Slot >= len(params) {
		return Type{}
	}
	return params[b.Slot]
}

// InterfaceArgument adds concrete dispatch evidence to a bound argument.
type InterfaceArgument struct {
	ArgumentBinding
	ParameterType, ArgumentType Ref
}

func (s *CallSite) Invokes(target Ref) bool {
	if s != nil {
		for _, p := range s.Targets {
			if p.Target == target {
				return true
			}
		}
	}
	return false
}
