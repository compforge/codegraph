package ir

// Signature belongs to the declaring symbol, even when a call crosses a file
// boundary. Preserve unknown slots so positional arguments and results align.
type Signature struct {
	Parameters []Type
	Results    []Type
	// InferenceConstraints are grouped by the declaration's type parameter slot.
	InferenceConstraints map[int][]InferenceConstraint
	// ResultConstraints project the expected result only for slots without input evidence.
	ResultConstraints map[int][]InferenceConstraint
}

// Parameter preserves unknown slots for both call arguments and callback contracts.
func (s Signature) Parameter(slot int) Type {
	if slot < 0 || slot >= len(s.Parameters) {
		return Type{}
	}
	return s.Parameters[slot]
}

// InferenceConstraint projects a slot from a positional argument or the expected result.
// For xs: Box<T[]>[], follow the array of Box, then remove the inner array.
type InferenceConstraint struct {
	Argument       int
	CallbackResult bool
	Path           []TypeProjection
	Layers         []TypeLayer
}

// TypeProjection selects a slot only after the declaration or intrinsic
// identity and surrounding layers match the signature.
type TypeProjection struct {
	// Index selects the value of a matching index signature. An empty
	// key domain requests the value type shared by enumerated entries.
	Signature TypeOperator // ParameterTypes or ReturnType on a returned function
	Index     bool
	Key       IntrinsicType
	Layers    []TypeLayer
	Symbol    SymbolID
	Intrinsic IntrinsicType
	Slot      int
}

// Result preserves the distinction between one result and no usable contract.
func (s Signature) Result() Type {
	if len(s.Results) == 1 {
		return s.Results[0]
	}
	return Type{}
}

// Library supplies type evidence without introducing declarations into the build.
type Library struct {
	Array LibraryType
	Types map[IntrinsicType]LibraryType
}

type LibraryType struct {
	Methods   map[string]LibraryMethod
	Iteration Type
}

// A library callback receives its context from the receiver. Its result
// may independently constrain a method type argument.
type LibraryMethod struct {
	Signature
	Callback LibraryCallback
}

// Argument locates the callback in the outer call. ElementParameter and
// IterationState.Parameter refer to positions inside that callback.
type LibraryCallback struct {
	Argument         int
	Parameters       []Type
	Transform        IterationTransform
	ElementParameter int // tested position for RefineElement
	State            *IterationState
}

// IndexSignature retains the value type at its definition. A finite
// domain admits just its named keys, never an arbitrary string.
type IndexSignature struct {
	Key   IntrinsicType
	Names []string
	Value ExpressionKey
}
