package ir

// CallOperand identifies the source expression and its lexical context.
// Callee may denote a variable holding a function, or be absent altogether.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
type CallOperand struct {
	Path string
	*Call
	Owner  int
	Callee *ReferenceBinding
}

func (q CallOperand) Location() SourceLocation {
	return SourceLocation{Path: q.Path, Span: q.Span}
}

func (q CallOperand) CalleeLocation() SourceLocation {
	return SourceLocation{Path: q.Path, Span: q.CalleeSpan()}
}

// DirectCall describes the evidence available for one application.
// Methods are borrowed from the operation-filtered member selection.
type DirectCall struct {
	Lookup  CallLookup
	Methods []MethodTarget
	Stored  CallableBinding // A value from the same selection when no method applies.
}

type CallLookup uint8

const (
	CallDisallowed CallLookup = iota // The checked operation cannot supply a target.
	SelectedMember                   // A known selection excludes independent name hints.
	HintsOnly
	CallableFallback     // Read the callable value only when no hint binds.
	CallableAlternatives // Method and function values can both reach this operand.
)

// UnboundCallee describes the operand when no target was established.
type UnboundCallee uint8

const (
	UncheckedCallee UnboundCallee = iota
	UnknownCallee
	DynamicCallee    // Value flow may still supply a callable.
	DisallowedCallee // The checker ruled out dispatch.
	BuiltinCallee
	PossibleBuiltin
)

// SingleCallee identifies a declaration safe for argument and result flow.
// +spec=Two independent proofs remain ambiguous even if they name the same
// declaration. The lexical callee alone never supplies an implementation.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func SingleCallee(proofs []UseBinding) (Ref, bool) {
	if len(proofs) != 1 || proofs[0].Confidence == Speculative || !proofs[0].Target.IsDeclaration() {
		return Ref{}, false
	}
	return proofs[0].Target, true
}
