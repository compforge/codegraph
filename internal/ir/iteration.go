package ir

// IterationMode separates the accepted source protocols from the
// consumer's treatment of each yielded value.
type IterationMode uint8

const (
	SyncIteration IterationMode = 1 << iota
	AsyncIteration
	AwaitYield
)

// IterationTransform augments a library result template when the callback
// changes the output element beyond ordinary signature substitution.
type IterationTransform uint8

const (
	MapElements IterationTransform = iota + 1
	RefineElement
)

// IterationState ties an initial operand to a callback parameter and the
// result through one method type argument. A nonzero WhenOmitted permits
// the first yield of that protocol to supply an absent initial operand.
type IterationState struct {
	InitialArgument int
	Parameter       int
	WhenOmitted     IterationMode
}

// TypePredicate names the argument constrained by a call. The type
// is always interpreted in the declaration's scope.
type TypePredicate struct {
	Kind      PredicateKind // TypeTest for a boolean result, Assertion or Truthiness for a normal return.
	Parameter int
	Type      ValueExpr
}
