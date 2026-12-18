package ir

// Signature belongs to the declaring symbol, even when a call crosses a file
// boundary. Preserve unknown slots so positional arguments and results align.
type Signature struct {
	Parameters []Type
	Results    []Type
	// Constraints are grouped by the declaration's type parameter slot.
	Constraints map[int][]TypeConstraint
}

// TypeConstraint describes how one positional argument supplies a type.
// For xs: Box<T[]>[], follow the array of Box, then remove the inner array.
type TypeConstraint struct {
	Argument int
	Path     []TypeProjection
	Layers   []TypeLayer
}

// TypeProjection selects an operand of a named generic application.
// Its symbol must match before the operand slot has meaning.
type TypeProjection struct {
	Layers []TypeLayer
	Symbol SymbolID
	Slot   int
}
