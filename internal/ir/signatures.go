package ir

// Signature belongs to the declaring symbol, even when a call crosses a file
// boundary. Preserve unknown slots so positional arguments and results align.
type Signature struct {
	Parameters []Type
	Results    []Type
	// InferenceConstraints are grouped by the declaration's type parameter slot.
	InferenceConstraints map[int][]InferenceConstraint
}

// Parameter preserves unknown slots for both call arguments and callback contracts.
func (s Signature) Parameter(slot int) Type {
	if slot < 0 || slot >= len(s.Parameters) {
		return Type{}
	}
	return s.Parameters[slot]
}

// InferenceConstraint describes how one positional argument supplies a type.
// For xs: Box<T[]>[], follow the array of Box, then remove the inner array.
type InferenceConstraint struct {
	Argument int
	Path     []TypeProjection
	Layers   []TypeLayer
}

// TypeProjection selects a slot only after the declaration or intrinsic
// identity and surrounding layers match the signature.
type TypeProjection struct {
	Layers    []TypeLayer
	Symbol    SymbolID
	Intrinsic IntrinsicType
	Slot      int
}
