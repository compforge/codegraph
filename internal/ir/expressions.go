package ir

import (
	"slices"
	"strings"
)

// ValueFlow is detached syntax. Sites identify expressions, declaration names
// and selector tokens within one file. Only the current build may bind them.
type ValueFlow struct {
	// Properties records complete written shapes only. A present key is
	// true for required members, false for optional ones. No map means unknown.
	Properties map[Span]map[string]bool
	// Indexes are attached to the owning declaration or structural site.
	Indexes map[Span][]IndexSignature
	// Copies maps a write to its source operand. It applies only where the write reaches a read.
	Copies     map[Span]Span
	Values     map[Span]ValueExpr
	Results    map[Span]ValueExpr
	Predicates map[Span]TypePredicate
	// Objects indexes only direct members of each written object type.
	Objects map[Span]map[string][]int
	Static  map[Span]bool
	// Contexts maps expressions and unannotated parameters to their immediate contexts.
	Contexts   map[Span]TypeContext
	Parameters map[Span][]ValueExpr
	// Bounds are written on lexical parameters. Defaults are not bounds.
	TypeBounds map[ExpressionKey]ValueExpr
	// Ordered operands are keyed by the full application span. They include
	// generic arguments, tuple and function slots, assertion targets and
	// query inputs. An AliasValue slot reads a value at its original site.
	TypeArguments map[Span][]ValueExpr
	// Arguments keeps positional expression sites only until the first spread.
	Arguments map[Span][]Span
	// CallbackNames identifies function operands for the callables pass.
	CallbackNames []Span
	// Literals retain property operands separately from declared object types.
	Literals map[Span]ObjectLiteral
	// Elements preserves the operand sites of complete array literals.
	Elements map[Span][]ArrayElement
}

// Each field indexes its last direct write and the number of spreads
// preceding it. A zero spread site means an unknown key may overwrite it.
type ObjectLiteral struct {
	Fields  map[string]ObjectField
	Spreads []Span
}

type ObjectField struct {
	Key          Span // source of the property, independent of its value expression
	Value        Span
	Declaration  int // -1 for a value without a member declaration
	AfterSpreads int
}

// A spread contributes the type yielded by its operand.
type ArrayElement struct {
	Span
	Spread bool
}

// AccessPath identifies a chain of static member reads by its root load and
// dotted path. Calls, computed keys and aliases start independent expressions.
func (v *ValueFlow) AccessPath(at Span) (Span, string) {
	var path []string
	for {
		expr := v.Values[at]
		switch expr.Op {
		case ValueName:
			slices.Reverse(path)
			return at, strings.Join(path, ".")
		case MemberValue:
			if expr.Input == at || expr.Name == "" {
				return Span{}, ""
			}
			path = append(path, expr.Name)
			at = expr.Input
		default:
			return Span{}, ""
		}
	}
}

// HasOperand reports whether detached syntax can seed receiver inference.
func (v *ValueFlow) HasOperand(site Span) bool {
	if v == nil {
		return false
	}
	_, expr := v.Values[site]
	return expr || v.Contexts[site].Kind == ParameterContext
}

// CopySource returns the operand at a reaching write. An immutable
// declaration carries its initializer on the declaration site itself.
func (v *ValueFlow) CopySource(site Span) Span {
	if input, ok := v.Copies[site]; ok {
		return input
	}
	return site
}

func (v *ValueFlow) RecordCopy(site, input Span, expr ValueExpr) {
	if v.Copies == nil {
		v.Copies = make(map[Span]Span)
	}
	v.Copies[site] = input
	v.Values[input] = expr
}

// MemberRules are applied at a use, keeping the defining shape immutable.
// Filters compose by intersection. The outermost explicit presence wins.
type MemberRules struct {
	Filters  []MemberFilter
	Presence PresenceMode
}

type PresenceMode uint8

const (
	DeclaredPresence PresenceMode = iota
	OptionalMembers
	RequiredMembers
)

func (m PresenceMode) Required(originallyRequired bool) bool {
	return m == RequiredMembers || m == DeclaredPresence && originallyRequired
}

// MemberFilter is an immutable restriction at one written type application.
// All restrictions along an alias chain must admit the selected member.
type MemberFilter struct {
	Include bool
	Names   []string
}

func (t Type) AllowsMember(name string) bool {
	for _, filter := range t.Filters {
		if slices.Contains(filter.Names, name) != filter.Include {
			return false
		}
	}
	return true
}

func (f MemberFilter) equal(other MemberFilter) bool {
	return f.Include == other.Include && slices.Equal(f.Names, other.Names)
}

// TypeExpression operates on slot zero of the written application.
// Binary operations read their key domain or target type from slot one.
// +link=component://docs/analysis.md#类型求值
type TypeExpression struct {
	Operator            TypeOperator
	Member              string
	Index               int
	Distributive        bool
	CheckedParameter    TypeParameter
	WhenTrue, WhenFalse TypeBranch
}

// A conditional reads the checked type and target from slots 0 and 1.
// Written branches use slots 2 and 3. A model can instead return the
// current alternative or the empty type without synthetic declarations.
type TypeBranch uint8

const (
	OperandBranch TypeBranch = iota
	InputBranch
	NeverBranch
)

type TypeOperator uint8

const (
	MemberType TypeOperator = iota + 1
	PositionType
	NumericIndexType
	StringIndexType
	ParameterTypes
	ReturnType
	AwaitedType
	NonNullableType
	PickType
	OmitType
	ConditionalType
)

// Unsupported expressions have no entry, so a missing type never becomes a name search.
type ValueExpr struct {
	Op         ValueOp
	Literal    *Literal
	Expression *TypeExpression
	Intrinsic  IntrinsicType
	Iteration  IterationMode
	Spread     bool // A spread terminates the proven positional arguments of a call.
	Position   int  // zero-based literal index or destructuring slot
	Compound   *Composition[ValueExpr]
	// Nullable marks a type path through a union with null or undefined.
	Nullable bool
	Optional bool // The declaring member can be absent independently of its value type.
	// Application identifies the type expression or call that supplies ordered arguments.
	Application     Span
	Input           Span
	Alternative     Span // second operand of a ChoiceValue
	Selector        Span // member token or the index expression of an element read
	Name, Qualifier string
	// Layers are ordered from outermost to innermost, so promises
	// of arrays and arrays of promises require different operations.
	Layers []TypeLayer
	MemberRules
}

type TypeLayer uint8

const (
	ArrayLayer TypeLayer = iota + 1
	PromiseLayer
	IterableLayer      // Carries a yielded type without granting indexed access.
	AsyncIterableLayer // Requires an asynchronous iteration step.
	EnumValueLayer     // The enum object has read-only constant members.
	ClassValueLayer    // The class itself exposes static members, distinct from its instances.
)

type ValueOp uint8

const (
	NamedType ValueOp = iota + 1
	IntrinsicValue
	ComputedType
	AssertedValue // TypeArgument slot zero records the target independently of Input.
	ArrayValue
	ObjectValue
	ObjectType
	FunctionType
	TypeQuery // A value referenced by a type annotation, without a runtime call.
	CompoundType
	ConstructedType
	InstanceType  // an instance of a proven class value
	ReceiverValue // Input is the declaring class name, Layers distinguishes static access.
	ValueName
	AliasValue
	DefaultValue // The initializer supplies a type, but a caller can supply a different value.
	ChoiceValue
	CallResult
	ElementValue
	MemberValue
	MethodResult
	AwaitValue
	IterationValue // for-of uses the iteration protocol.
	BindingElement // A fixed position in a destructuring pattern.
	IndexedValue   // A literal index, distinct from a computed ElementValue.
)

// TypeContext describes one step from an expression to its expected type.
// Parent belongs to the same file. Only an annotation carries written syntax.
type TypeContext struct {
	Kind       ContextKind
	Parent     Span
	Annotation *ValueExpr
	Member     string
	Slot       int
}

type ContextKind uint8

const (
	AnnotationContext ContextKind = iota + 1
	ArgumentContext
	MemberContext
	ElementContext
	ParameterContext
	ReturnContext
	TransparentContext
)
