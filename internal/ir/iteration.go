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
	FlattenArrays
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

// TypePredicate describes a positive test in the declaring scope.
// Its asserted type is independent of the function's boolean result.
type TypePredicate struct {
	Parameter int
	Type      ValueExpr
}
