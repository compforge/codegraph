package ir

// Signature belongs to the declaring symbol, even when a call crosses a file
// boundary. Preserve unknown slots so positional arguments and results align.
// Module languages can materialize parameters, results and generic constraints
// independently. A registered signature can still have unrequested parts.
// +link=component://docs/analysis.md#按需读取签名
type Signature struct {
	Parameters []Type // fixed positions
	Rest       *Type  // nil for a closed list, an unknown type for an unresolved tail
	Results    []Type
	// InferenceConstraints are grouped by the declaration's type parameter slot.
	InferenceConstraints SlotConstraints
	// ResultConstraints project the expected result only for slots without input evidence.
	ResultConstraints SlotConstraints
}

// Parameter selects a fixed slot. A rest position needs type evaluation.
func (s Signature) Parameter(slot int) Type {
	if slot < 0 || slot >= len(s.Parameters) {
		return Type{}
	}
	return s.Parameters[slot]
}

// SlotConstraints groups the evidence required by each type parameter of one declaration.
type SlotConstraints map[int][]InferenceConstraint

// InferenceConstraint projects a slot from a positional argument or the expected result.
// For xs: Box<T[]>[], follow the array of Box, then remove the inner array.
type InferenceConstraint struct {
	// Contextual marks a return path through a callback that takes this
	// same slot as an input. Independent evidence can break the cycle.
	Contextual bool
	Argument   int
	Path       []TypeProjection
	Layers     []TypeLayer
}

// TypeProjection matches the enclosing layers before selecting a member
// or a slot. A named constructor may also have property constraints.
type TypeProjection struct {
	Await     string        // Protocol member checked before adopting a plain value.
	Iteration IterationMode // Project the yielded element of the input.
	Width     int           // Nonzero requires an exact tuple arity.
	Property  string        // Named field of a structural parameter
	Optional  bool          // An omitted property contributes no evidence.
	Signature TypeOperator  // ParameterTypes or ReturnType on the current signature
	// Index selects the value of a matching index signature. An empty
	// key domain requests the value type shared by enumerated entries.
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
	// Applications maps declaration names to models with constructor slots.
	Applications map[string]IntrinsicType
	Layers       map[TypeLayer]LibraryType
	Types        map[IntrinsicType]LibraryType
}

// LibraryIndex describes a successful read for any of the given key kinds.
// A result can name its own model without constructing a cyclic type.
type LibraryIndex struct {
	Keys  []IntrinsicType
	Value Type
}

// Index is the model's open index. Container operations belong to the outer layer.
func (l Library) Index(t Type) *LibraryIndex {
	if len(t.Layers) != 0 || t.Intrinsic == "" {
		return nil
	}
	return l.Types[t.Intrinsic].Index
}

// IsDynamic applies only to the modeled value, not its containers.
func (l Library) IsDynamic(t Type) bool {
	return len(t.Layers) == 0 && t.Intrinsic != "" && l.Types[t.Intrinsic].Dynamic
}

type LibraryType struct {
	Index       *LibraryIndex
	Dynamic     bool // Runtime checks can determine the shape independently of static annotations.
	Closed      bool // Only a complete record can prove the absence of an unlisted property.
	Constructor SlotConstraints
	Methods     map[string]LibraryMethod
	Properties  map[string]*Type // Required fields, with the same model slots as methods.
	Iteration   Type
}

// A library callback receives its context from the receiver. Its result
// may independently constrain a method type argument.
type LibraryMethod struct {
	Signature
	Callback LibraryCallback
	// InferredArity limits this result rule to a complete positional call
	// with inferred type arguments. Zero leaves the signature unrestricted.
	InferredArity int
	// Collect transforms the inferred collection argument before substitution.
	// Flatten removes nested array layers from the result. Mapped
	// results use one layer. Other calls accept an optional depth.
	Collect IterationMode
	// CollectedElement optionally shapes each yielded value using model slot zero.
	CollectedElement *Type
	Flatten          bool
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
	Domain ExpressionKey // deferred key type when Key and Names are not known at extraction
	Key    IntrinsicType
	Names  []string
	Value  ExpressionKey
}
