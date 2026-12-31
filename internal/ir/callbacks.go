package ir

// CallbackSource is one step in the provenance of a callable value.
// Q identifies a read in its evaluation context. Sources borrow their
// input lists for one query and never become part of a saved graph.
// +link=component://docs/compiler/analysis.md#跨函数值流
type CallbackSource[Q comparable] struct {
	Kind      CallbackSourceKind
	At        SourceLocation  // Evidence for a binding, written alias or result.
	Target    Ref             // Binding.
	Next      Q               // Alias or forward.
	Arguments ArgumentSources // Observed calls at a parameter entry.
	Inputs    []Q             // Alternative definitions or return expressions.
}

type CallbackSourceKind uint8

const (
	CallbackUnknown CallbackSourceKind = iota
	CallbackEmpty                      // A known value with no callable target.
	CallbackBinding
	CallbackForward // Preserve the proof unchanged.
	CallbackAlias   // A written copy can locate a direct binding.
	CallbackArguments
	CallbackAlternatives
	CallbackResult
)

// CallbackCandidate keeps distinct injections of the same declaration comparable.
type CallbackCandidate struct {
	Target Ref
	Source SourceLocation
	Basis  string
}

func (c CallbackCandidate) Binding() UseBinding {
	confidence := Speculative
	if c.Basis == "callable_binding" {
		confidence = Constrained
	}
	at := c.Source
	return UseBinding{Target: c.Target, Evidence: Evidence{Basis: c.Basis, Confidence: confidence, Location: &at}}
}
