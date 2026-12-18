package semantic

// The same span can supply independent facts in the inference worklist.
type ExpressionRole uint8

const (
	ExpressionType ExpressionRole = iota
	DeclarationType
	FunctionResult
	ExpectedType
)

// ExpressionKey identifies a detached operand, either a source span or a
// language-owned pointer to an immutable shape (including synthetic operands).
type ExpressionKey struct {
	Path string
	Span
	Shape Extension
	Role  ExpressionRole
}

// DeclarationTypeKey is shared by all reads of one binding. The name span
// also identifies private bindings without a published declaration.
func DeclarationTypeKey(path string, name Span) ExpressionKey {
	return ExpressionKey{Path: path, Span: name, Role: DeclarationType}
}

func ResultKey(path string, name Span) ExpressionKey {
	return ExpressionKey{Path: path, Span: name, Role: FunctionResult}
}

func ExpectedTypeKey(path string, at Span) ExpressionKey {
	return ExpressionKey{Path: path, Span: at, Role: ExpectedType}
}

// Type identifies a named or anonymous symbol with ordered outer layers,
// or a structural type interpreted by its language at the defining site.
type Type struct {
	Symbol     SymbolID
	Layers     []TypeLayer
	Filters    []MemberFilter
	Structural ExpressionKey
	Compound   *Composition[Type]
	// Application identifies the type arguments at their original lexical site.
	Application ExpressionKey
	Confidence  Confidence
}

// Composition preserves the same operator from written operands to resolved
// constituents. Each part keeps its lexical site, filters and type arguments.
// The complete composition is a single receiver, not a set of solver candidates.
type Composition[T any] struct {
	Kind  CompositionKind
	Parts []T
}

type CompositionKind uint8

const (
	Union CompositionKind = iota + 1
	Intersection
)

func (t Type) Known() bool {
	return t.Symbol.Anchor.IsDeclaration() || t.Structural.Path != "" || t.Compound != nil
}

type TypeSet []Type

// Value is the result of evaluating one expression in this snapshot.
// Inputs are direct type dependencies, including reads from previous solves.
// They do not establish runtime data flow or public symbol dependencies.
type Value struct {
	Inputs []ExpressionKey
	Types  TypeSet
}

type ValueGraph struct {
	known map[ExpressionKey]Value
	Steps int
	limit int
}

func NewValueGraph(limit int) ValueGraph {
	return ValueGraph{known: make(map[ExpressionKey]Value), limit: limit}
}

// Lookup distinguishes an evaluated expression with no type proof from an
// expression outside the demand set. Slices belong to the graph.
func (f *ValueGraph) Lookup(site ExpressionKey) (Value, bool) {
	v, ok := f.known[site]
	return v, ok
}

// Read is the read-only input to member and call resolution.
func (f *ValueGraph) Read(site ExpressionKey) TypeSet { return f.known[site].Types }
