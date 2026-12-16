package semantic

import (
	"context"
	"iter"
)

// CallSite records one application after semantic classification. The callee
// can bind to an interface while dispatch contributes additional targets.
type CallSite struct {
	Ordinal, Owner int
	Callee         *ReferenceBinding
	Targets        []TargetProof
	Gap            string
}

type TargetProof struct {
	Target     Ref
	Basis      string
	Confidence Confidence
	Location   *SourceLocation
}

// CalleeAt exposes the name binding before applications are classified.
func (g *Graph) CalleeAt(path string, at Span) *ReferenceBinding {
	if i, ok := g.callees[SourceLocation{Path: path, Span: at}]; ok {
		return &g.Bindings[i]
	}
	return nil
}

// +spec=Only an application's own callee binding can reclassify it as a conversion.
// +link=component://docs/compiler.md
func (g *Graph) Classify(ctx context.Context) error {
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for i, c := range f.Calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := CallSite{Ordinal: i, Owner: EnclosingDeclaration(f, c.Span)}
			site.Callee = g.CalleeAt(path, c.NameSpan)
			if site.Callee != nil && site.Callee.Operation == TypeConversion {
				continue
			}
			g.Calls[path] = append(g.Calls[path], site)
		}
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

func (g *Graph) BindCall(site *CallSite, limit int, proofs ...TargetProof) error {
	if len(proofs) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	g.proofs += len(proofs)
	site.Targets = append(site.Targets, proofs...)
	return nil
}

// ArgumentBinding records observed concrete input to an interface slot.
// Dispatch can use this evidence without reinterpreting call syntax.
type ArgumentBinding struct {
	Site                        SourceLocation
	Callee                      Ref
	Slot                        int
	ParameterType, ArgumentType Ref
}

func (s *CallSite) invokes(target Ref) bool {
	if s != nil {
		for _, p := range s.Targets {
			if p.Target == target {
				return true
			}
		}
	}
	return false
}
