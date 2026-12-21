package ir

import (
	"slices"
	"strings"
)

// ValueFlow is detached syntax. Sites identify expressions, declaration names
// and selector tokens within one file. Only the current build may bind them.
type ValueFlow struct {
	// Constructors maps each class name to its unique construct signature declaration.
	Constructors map[Span]int
	// FieldInitializers connects stable fields to their value expressions.
	FieldInitializers map[Span]Span
	// FunctionLiterals identifies the declaration owning an expression body.
	FunctionLiterals map[Span]int
	// Properties describes a complete written body. True means required.
	// Absence is conclusive only after every written base has been resolved.
	Properties    map[Span]map[string]bool
	PropertyBases map[Span][]Span
	// Indexes are attached to the owning declaration or structural site.
	Indexes map[Span][]IndexSignature
	// NonNull marks the operand sites consumed under a nullish guard or assertion.
	NonNull map[Span]bool
	// ConditionAliases maps an immutable store to the guard implied by a
	// truthy read. Its subject must still be valid at the branch.
	ConditionAliases map[FlowAccess]*Guard
	// CapturedWrites marks storage writable from a deferred body.
	CapturedWrites map[FlowVariable]bool
	// MemberWrites records direct field stores. An empty name may overwrite any key.
	MemberWrites map[Span]MemberWrite
	// ParameterWrites is keyed by declaration name. CallArguments records
	// potential receiver loads evaluated before a direct invocation.
	ParameterWrites map[Span]ParameterWrite
	CallArguments   map[Span]CallArgument
	// WriteSources maps a store to the expression evaluated at that write.
	WriteSources map[Span]Span
	Values       map[Span]ValueExpr
	Results      map[Span]ValueExpr
	Predicates   map[Span]TypePredicate
	// Objects indexes direct members by object type span or by the name
	// of a declaration that permits structural inference.
	Objects map[Span]map[string][]int
	Static  map[Span]bool
	// Contexts maps expressions and unannotated parameters to their immediate contexts.
	Contexts   map[Span]TypeContext
	Parameters map[Span][]ValueExpr
	// ParameterSites preserves the entry definitions in positional order.
	// Unmodeled patterns occupy their slot without supplying an identity.
	ParameterSites map[Span][]Span
	// FixedArity requires a one-to-one positional match for modeled signatures.
	FixedArity bool
	// Receivers are keyed by the enclosing callable or field, separately
	// from its positional parameters and the value of the function itself.
	Receivers map[Span]ReceiverBinding
	// ComputedBases retains a base type expression in the derived scope.
	// Its member filters and arguments belong to each use of the receiver.
	ComputedBases map[Span]ValueExpr
	// RestParameters holds the trailing sequence separately from fixed
	// slots, keyed by the declaration name or structural function type.
	RestParameters map[Span]ValueExpr
	// Bounds are written on lexical parameters. Defaults are not bounds.
	TypeBounds map[ExpressionKey]ValueExpr
	// TypeDefaults preserves declaration slots, including required parameters
	// preceding the first default. Templates are resolved in the owner's file.
	TypeDefaults map[Span][]TypeParameterDefault
	// Ordered operands are keyed by the full application span. They include
	// generic arguments, tuple and function slots, assertion targets and
	// query inputs. An AliasValue slot reads a value at its original site.
	TypeArguments map[Span][]ValueExpr
	// Arguments keeps positional expression sites only until the first spread.
	Arguments map[Span][]Span
	// IntegerArguments preserves non-negative constants independently of
	// their widened numeric type. A missing entry is distinct from zero.
	IntegerArguments map[Span]int
	// StringArguments preserves literal keys independently of string widening.
	StringArguments map[Span]string
	// CallbackNames identifies function operands for the callables pass.
	CallbackNames []Span
	// Literals retain property operands separately from declared object types.
	Literals map[Span]ObjectLiteral
	// ReceiverUses lists selectors which can take the address of a value
	// unless member lookup proves they are field accesses.
	ReceiverUses map[Span][]Span
	// Elements preserves the operand sites of complete array literals.
	Elements map[Span][]ArrayElement
}

// ReceiverBinding identifies a receiver source before type inference.
// A written parameter, even an unresolved one, owns its receiver slot.
// +link=component://docs/analysis.md#接收者绑定
type ReceiverBinding struct {
	Parameter     *ValueExpr
	Class, Object Span
	Static        bool
}

// TypeParameterDefault associates the template with value parameters
// mentioning this slot, even when their inference pattern is unsupported.
type TypeParameterDefault struct {
	Site     Span // Present even when the written type cannot be resolved.
	Template ValueExpr
	Inputs   []int
}

// Each field indexes its last direct write and the number of spreads
// preceding it. A zero spread site means an unknown key may overwrite it.
type ObjectLiteral struct {
	Shape Extension // explicit aggregate type, if supplied by the language
	// A filtered copy excludes keys before considering the spread source.
	IncompleteKeys bool
	Filter         *MemberFilter
	Fields         map[string]ObjectField
	Spreads        []Span
}

type ObjectField struct {
	Literal      *Literal
	Span         Span // full property assignment, including its initializer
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

// RecordFunctionLiteral links an expression to its declaration after
// declaration ordering is final. The full span distinguishes nested bodies.
func (f *Facts) RecordFunctionLiteral(i int) {
	if f.Values == nil {
		f.Values = &ValueFlow{}
	}
	if f.Values.FunctionLiterals == nil {
		f.Values.FunctionLiterals = map[Span]int{}
	}
	f.Values.FunctionLiterals[f.Declarations[i].Span] = i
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
			// A single key containing a dot cannot identify a nested path.
			if expr.Input == at || expr.Name == "" || strings.Contains(expr.Name, ".") {
				return Span{}, ""
			}
			path = append(path, expr.Name)
			at = expr.Input
		default:
			return Span{}, ""
		}
	}
}

// HasOperand reports whether syntax can seed a receiver independently of reaching writes.
func (v *ValueFlow) HasOperand(site Span) bool {
	if v == nil {
		return false
	}
	expr, ok := v.Values[site]
	return ok && !expr.InitializerOnly || v.Contexts[site].Kind == ParameterContext
}

// +spec=A read depends on the operands of all its reaching writes. A path
// without a value or a store without a modeled source prevents a partial join.
// +link=component://docs/analysis.md#局部值流
func (g *Graph) ValueSources(at SourceLocation) []Span {
	defs := g.Index.Reaching[at.Path].Uses[at.Span]
	flow := g.Scope.Files[at.Path].Values
	if flow == nil || defs.MayBeUnbound || len(defs.Sites) == 0 {
		return nil
	}
	sources := make([]Span, len(defs.Sites))
	for i, site := range defs.Sites {
		input, ok := flow.WriteSources[site]
		if !ok {
			// Immutable aliases carry the initializer on the declaration.
			if flow.Values[site].Op != AliasValue {
				return nil
			}
			input = site
		}
		sources[i] = input
	}
	return sources
}

func (v *ValueFlow) RecordWrite(site, input Span, expr ValueExpr) {
	if v.WriteSources == nil {
		v.WriteSources = make(map[Span]Span)
	}
	v.WriteSources[site] = input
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

// MemberFilter restricts a written type or the keys copied into a new object.
// All restrictions along an alias chain must admit the selected member.
type MemberFilter struct {
	Include bool
	Names   []string
}

func (f MemberFilter) Allows(name string) bool {
	return slices.Contains(f.Names, name) == f.Include
}

func (t Type) AllowsMember(name string) bool {
	for _, filter := range t.Filters {
		if !filter.Allows(name) {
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
	Op              ValueOp
	Literal         *Literal
	Expression      *TypeExpression
	Intrinsic       IntrinsicType
	Iteration       IterationMode
	InitializerOnly bool // A projected write shares the binding token but cannot seed its declaration type.
	Spread          bool // A spread terminates the proven positional arguments of a call.
	Position        int  // zero-based literal index or destructuring slot
	Compound        *Composition[ValueExpr]
	// Nullable marks a type path through a union with null or undefined.
	Nullable bool
	Optional bool // The declaring member can be absent independently of its value type.
	// Application identifies the type expression or call that supplies ordered arguments.
	Application     Span
	Input           Span
	Alternative     Span // second operand of a choice or binary operation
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
	ErasedValue   // Discard static types while retaining independent data provenance.
	ArrayValue
	ObjectValue
	ObjectType
	FunctionType
	TypeQuery // A value referenced by a type annotation, without a runtime call.
	CompoundType
	ConstructedType
	InstanceType  // an instance of a proven class value
	ReceiverValue // Input identifies the owner in Receivers.
	ValueName
	AliasValue
	DefaultValue // The initializer supplies a type, but a caller can supply a different value.
	ChoiceValue
	AddValue        // String concatenation or numeric addition.
	ArithmeticValue // Arithmetic without concatenation.
	NumericUpdate   // Read-modify-write preserving a proven number.
	CallResult
	ElementValue
	MemberValue
	MethodResult
	AwaitValue     // Name identifies the protocol member that can override plain-value adoption.
	IterationValue // for-of uses the iteration protocol.
	BindingElement // A fixed position in a destructuring pattern.
	BindingSuffix  // All elements from Position onwards.
	IndexedValue   // A literal index, distinct from a computed ElementValue.
)

// TypeContext describes one step from an expression to its expected type.
// Parent belongs to the same file. Only an annotation carries written syntax.
type TypeContext struct {
	Kind               ContextKind
	Parent             Span
	Annotation         *ValueExpr
	Member             string
	Slot               int
	Awaited            bool // async return expressions consume the resolved result
	Rest               bool // a parameter binding collects the suffix starting at Slot
	ImplicitParameters bool // an inline callback needs its parameter types from this context
}

type ContextKind uint8

const (
	AnnotationContext ContextKind = iota + 1
	ArgumentContext
	AssignmentContext
	MemberContext
	ElementContext
	ParameterContext
	ReturnContext
	TransparentContext
	FallbackContext // Use the left operand's value type when the choice has no outer contract.
)
