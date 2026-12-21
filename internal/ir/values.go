package ir

import (
	"slices"
	"strings"
)

// The same span can supply independent facts in the inference worklist.
type ExpressionRole uint8

const (
	ExpressionType ExpressionRole = iota
	DeclarationType
	FunctionResult
	TypeArgument
	TypeBound
	TypeDefault
	ReceiverType
	ExpectedType
	ArrayReceiver // Array members whose signatures are independent of element types.
)

// ExpressionKey identifies a detached operand, either a source span or a
// language-owned pointer to an immutable shape (including synthetic operands).
type ExpressionKey struct {
	Path string
	Span
	Shape Extension
	Role  ExpressionRole
	Slot  int // TypeArgument, TypeBound or TypeDefault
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
	// A library signature has local slots but no source declaration.
	Model bool
	Owner SourceLocation
	Slot  int
}

// BoundKey identifies the upper bound in the declaring scope, independently
// of any type argument supplied at an application.
func (p TypeParameter) BoundKey() ExpressionKey {
	return ExpressionKey{Path: p.Owner.Path, Span: p.Owner.Span, Role: TypeBound, Slot: p.Slot}
}

func (p TypeParameter) DefaultKey() ExpressionKey {
	return ExpressionKey{Path: p.Owner.Path, Span: p.Owner.Span, Role: TypeDefault, Slot: p.Slot}
}

func (p TypeParameter) Valid() bool { return p.Model || p.Owner.Path != "" }

// TypeReference locates ordered arguments of an application. Arguments
// can be solver facts or directly supplied types, including detached Go
// shapes. Synthesized operands may replace a prefix of written slots.
type TypeReference struct {
	Application SourceLocation
	Operands    []Type
}

func (r TypeReference) equal(other TypeReference) bool {
	return r.Application == other.Application && slices.EqualFunc(r.Operands, other.Operands, Type.SameType)
}

// TypeMapper binds slots from the innermost application outwards. A
// source-less owner belongs to the current library signature only.
type TypeMapper []Substitution

// DefaultRange identifies omitted slots in [First, End). Slots at or
// beyond End are unavailable while instantiating an earlier default.
type DefaultRange struct {
	First, End int
}

type Substitution struct {
	Owner    SourceLocation
	Defaults *DefaultRange
	// A distributed condition rebinds just its checked parameter.
	Single bool
	Slot   int
	TypeReference
}

func (m TypeMapper) Equal(other TypeMapper) bool {
	return slices.EqualFunc(m, other, func(a, b Substitution) bool {
		if a.Defaults != b.Defaults && (a.Defaults == nil || b.Defaults == nil || *a.Defaults != *b.Defaults) {
			return false
		}
		return a.Owner == b.Owner && a.Single == b.Single && a.Slot == b.Slot && a.TypeReference.equal(b.TypeReference)
	})
}

// IntrinsicType identifies facts that have no declaration in the build.
type IntrinsicType string

const (
	External    IntrinsicType = "external" // Imported type with proven origin but no member signatures.
	Unknown     IntrinsicType = "unknown"  // Explicit top type, distinct from a pending solver fact.
	Never       IntrinsicType = "never"
	Null        IntrinsicType = "null"
	Undefined   IntrinsicType = "undefined" // A proven absent value, never a pending operand.
	Number      IntrinsicType = "number"
	Boolean     IntrinsicType = "boolean"
	BigInt      IntrinsicType = "bigint"
	SymbolValue IntrinsicType = "symbol"
	String      IntrinsicType = "string"
	Callback    IntrinsicType = "callback" // modeled parameter slots without a source declaration
	EmptyArray  IntrinsicType = "empty_array"
	Tuple       IntrinsicType = "tuple"
)

// Type preserves symbolic parameters, named and structural types, and
// compositions. A known type need not have a concrete member scope yet.
type Type struct {
	Intrinsic IntrinsicType
	// An expression is a symbolic type until a use supplies its bindings.
	Expression *TypeExpression
	TypeReference
	Parameter TypeParameter
	Bindings  TypeMapper
	Symbol    SymbolID
	Layers    []TypeLayer
	MemberRules
	Fresh      bool // Direct object literals sharing a widening context at a value join.
	Nullable   bool // A nullish alternative precludes a closed literal domain.
	Literal    *Literal
	Structural ExpressionKey
	Compound   *Composition[Type]
	TupleView  *TupleView
	Confidence Confidence
}

// TupleView denotes (prefix ++ tail)[start:]. Split counts the original
// prefix slots. Both inputs retain their own bindings and operand sites.
type TupleView struct {
	Prefix, Tail Type
	Start, Split int
	// AwaitElements applies after the selected slot's substitutions.
	AwaitElements    bool
	CollectedElement *Type // Instantiate only after selecting and awaiting a slot.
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

// Never is the empty type. A container such as never[] still has values.
func (t Type) IsNever() bool {
	return t.Intrinsic == Never && len(t.Layers) == 0 && !t.Nullable
}

// IsUnknown identifies the unwrapped top type. An array of unknown
// elements still carries an array's operations and iteration protocol.
func (t Type) IsUnknown() bool {
	return t.Intrinsic == Unknown && len(t.Layers) == 0
}

// SplitDeclarationType separates nullability of the whole value from
// its one supported container. Nullability inside a container is not encoded.
func SplitDeclarationType(ref string) (id string, layer TypeLayer, nullable bool) {
	if inner, ok := strings.CutPrefix(ref, "Nullable<"); ok {
		if value, ok := strings.CutSuffix(inner, ">"); ok {
			ref, nullable = value, true
		}
	}
	if id, ok := strings.CutSuffix(ref, "[]"); ok {
		return id, ArrayLayer, nullable
	}
	if inner, ok := strings.CutPrefix(ref, "Promise<"); ok {
		if id, ok := strings.CutSuffix(inner, ">"); ok {
			return id, PromiseLayer, nullable
		}
	}
	return ref, 0, nullable
}

// DeclarationType decodes a snapshot reference. The caller validates
// declaration IDs against the snapshot before any use in analysis.
//
// +spec=Only registered models accept a complete set of atomic arguments.
// Inline operands bind model slots without a synthetic application site.
// +link=component://docs/languages.md#声明环境
func (l Library) DeclarationType(ref string) Type {
	id, layer, nullable := SplitDeclarationType(ref)
	var t Type
	if name, args, applied := strings.Cut(id, "<"); applied {
		kind := l.Applications[name]
		width := len(l.Types[kind].Constructor)
		body, closed := strings.CutSuffix(args, ">")
		if !closed || width == 0 || strings.Count(body, ",")+1 != width {
			return Type{}
		}
		t = Type{Intrinsic: kind, Confidence: Constrained}
		t.Operands = make([]Type, 0, width)
		for arg := range strings.SplitSeq(body, ",") {
			value := declarationAtom(arg)
			if !value.Known() {
				return Type{}
			}
			t.Operands = append(t.Operands, value)
		}
	} else if id == "?" && layer != 0 {
		t = Type{Intrinsic: Unknown, Confidence: Constrained}
	} else {
		t = declarationAtom(id)
		if !t.Known() {
			return Type{}
		}
	}
	t.Nullable = nullable
	if layer != 0 {
		t.Layers = []TypeLayer{layer}
	}
	return t
}

func declarationAtom(id string) Type {
	switch id {
	case "", "?", "this":
		return Type{}
	case "string", "number", "boolean":
		return Type{Intrinsic: IntrinsicType(id), Confidence: Constrained}
	}
	if strings.ContainsAny(id, "<>[]") {
		return Type{}
	}
	return Type{Intrinsic: DeclaredIntrinsic(id), Confidence: Constrained}
}

const declarationPrefix = "declaration:"

func DeclaredIntrinsic(id string) IntrinsicType { return IntrinsicType(declarationPrefix + id) }

// DeclarationID names a record in the build's external declaration inventory.
func (t Type) DeclarationID() string {
	if len(t.Layers) == 0 {
		if id, ok := strings.CutPrefix(string(t.Intrinsic), declarationPrefix); ok {
			return id
		}
	}
	return ""
}

func (t Type) IsExternal() bool {
	return t.Intrinsic == External && len(t.Layers) == 0
}

func (t Type) Known() bool {
	return t.Expression != nil || t.Intrinsic != "" || t.Parameter.Valid() || t.Symbol.Anchor.IsDeclaration() || t.Structural.Path != "" || t.Compound != nil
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

func sameElement(a, b *Type) bool {
	return a == b || a != nil && b != nil && a.SameType(*b)
}

func (old Type) SameType(next Type) bool {
	if old.Literal != next.Literal && (old.Literal == nil || next.Literal == nil || *old.Literal != *next.Literal) {
		return false
	}
	if old.Expression != next.Expression && (old.Expression == nil || next.Expression == nil || *old.Expression != *next.Expression) {
		return false
	}
	if a, b := old.TupleView, next.TupleView; a != b {
		if a == nil || b == nil || a.Start != b.Start || a.Split != b.Split || a.AwaitElements != b.AwaitElements ||
			!sameElement(a.CollectedElement, b.CollectedElement) || !a.Prefix.SameType(b.Prefix) || !a.Tail.SameType(b.Tail) {
			return false
		}
	}
	if old.Compound != next.Compound {
		if old.Compound == nil || next.Compound == nil || old.Compound.Kind != next.Compound.Kind ||
			!slices.EqualFunc(old.Compound.Parts, next.Compound.Parts, Type.SameType) {
			return false
		}
	}
	return old.Fresh == next.Fresh && old.Nullable == next.Nullable && old.Intrinsic == next.Intrinsic && old.Presence == next.Presence && old.TypeReference.equal(next.TypeReference) &&
		old.Parameter == next.Parameter && old.Bindings.Equal(next.Bindings) &&
		old.Symbol == next.Symbol && old.Structural == next.Structural &&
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
