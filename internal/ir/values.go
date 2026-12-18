package ir

import "slices"

// The same span can supply independent facts in the inference worklist.
type ExpressionRole uint8

const (
	ExpressionType ExpressionRole = iota
	DeclarationType
	FunctionResult
	TypeArgument
	TypeBound
	ExpectedType
)

// ExpressionKey identifies a detached operand, either a source span or a
// language-owned pointer to an immutable shape (including synthetic operands).
type ExpressionKey struct {
	Path string
	Span
	Shape Extension
	Role  ExpressionRole
	Slot  int // TypeArgument or TypeBound
}

// DeclarationTypeKey is shared by all reads of one binding. The name span
// also identifies private bindings without a published declaration.
func DeclarationTypeKey(path string, name Span) ExpressionKey {
	return ExpressionKey{Path: path, Span: name, Role: DeclarationType}
}

func ResultKey(path string, owner Span) ExpressionKey {
	return ExpressionKey{Path: path, Span: owner, Role: FunctionResult}
}

func ExpectedTypeKey(path string, at Span) ExpressionKey {
	return ExpressionKey{Path: path, Span: at, Role: ExpectedType}
}

// TypeParameter identifies a lexical binder independently of its spelling.
type TypeParameter struct {
	Owner SourceLocation
	Slot  int
}

// BoundKey identifies the upper bound in the declaring scope, independently
// of any type argument supplied at an application.
func (p TypeParameter) BoundKey() ExpressionKey {
	return ExpressionKey{Path: p.Owner.Path, Span: p.Owner.Span, Role: TypeBound, Slot: p.Slot}
}

// A substitution maps the slots of one declaration to operands at
// one use. Frames run from the innermost application to the outermost.
type Substitution struct {
	Owner, Application SourceLocation
}

// IntrinsicType identifies facts that have no declaration in the build.
type IntrinsicType string

const (
	Number     IntrinsicType = "number"
	EmptyArray IntrinsicType = "empty_array"
	Tuple      IntrinsicType = "tuple"
)

// Type preserves symbolic parameters, named and structural types, and
// compositions. A known type need not have a concrete member scope yet.
type Type struct {
	Intrinsic IntrinsicType
	// An expression is a symbolic type until a use supplies its bindings.
	Expression *TypeExpression
	// Written applications refer to lazy slots at Application. Synthesized
	// tuples have no source site and carry their ordered operands directly.
	Operands   []Type
	Parameter  TypeParameter
	Bindings   []Substitution
	Symbol     SymbolID
	Layers     []TypeLayer
	Filters    []MemberFilter
	Structural ExpressionKey
	Compound   *Composition[Type]
	// Application identifies the type arguments at their original lexical site.
	Application SourceLocation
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
	return t.Expression != nil || t.Intrinsic != "" || t.Parameter.Owner.Path != "" || t.Symbol.Anchor.IsDeclaration() || t.Structural.Path != "" || t.Compound != nil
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

// Charge accounts for type work done by a language rule or a solver task.
func (f *ValueGraph) Charge(count int) error {
	if f.limit > 0 && count > f.limit-f.Steps {
		return &LimitError{"TypeSteps", f.Steps, count, f.limit}
	}
	f.Steps += count
	return nil
}

func (old Type) SameType(next Type) bool {
	if old.Expression != next.Expression && (old.Expression == nil || next.Expression == nil || *old.Expression != *next.Expression) {
		return false
	}
	if old.Compound != next.Compound {
		if old.Compound == nil || next.Compound == nil || old.Compound.Kind != next.Compound.Kind ||
			!slices.EqualFunc(old.Compound.Parts, next.Compound.Parts, Type.SameType) {
			return false
		}
	}
	return old.Intrinsic == next.Intrinsic && slices.EqualFunc(old.Operands, next.Operands, Type.SameType) &&
		old.Parameter == next.Parameter && slices.Equal(old.Bindings, next.Bindings) &&
		old.Symbol == next.Symbol && old.Structural == next.Structural && old.Application == next.Application &&
		slices.Equal(old.Layers, next.Layers) && slices.EqualFunc(old.Filters, next.Filters, MemberFilter.equal)
}

func (set *TypeSet) Merge(next Type) bool {
	for i, old := range *set {
		if !old.SameType(next) {
			continue
		}
		if old.Confidence.Stronger(next.Confidence) == old.Confidence {
			return false
		}
		(*set)[i] = next
		return true
	}
	*set = append(*set, next)
	return true
}

func (f *ValueGraph) Record(key ExpressionKey, value Value) { f.known[key] = value }
func (f *ValueGraph) Len() int                              { return len(f.known) }
