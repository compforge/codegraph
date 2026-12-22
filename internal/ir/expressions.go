package ir

import (
	"slices"
	"strings"
)

// ValueFlow retains file-local operands and writes independently of the
// types or member selections a compiler proves for a single snapshot.
// +link=component://docs/ir.md#表达式值类型与绑定
type ValueFlow struct {
	// FunctionLiterals identifies the declaration owning an expression body.
	FunctionLiterals map[Span]int
	// Properties describes a complete written body. True means required.
	// Absence is conclusive only after every written base has been resolved.
	Properties    map[Span]map[string]bool
	PropertyBases map[Span][]Span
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
	Static       map[Span]bool
	// ParameterSites preserves the entry definitions in positional order.
	// Unmodeled patterns occupy their slot without supplying an identity.
	ParameterSites map[Span][]Span
	// FixedArity requires a one-to-one positional match for modeled signatures.
	FixedArity bool
	// Arguments keeps positional expression sites only until the first spread.
	Arguments map[Span][]Span
	// CallbackNames identifies function operands for the callables pass.
	CallbackNames []Span
	// Literals retain property operands separately from declared object types.
	Literals map[Span]ObjectLiteral
	// ReceiverUses lists selectors which can take the address of a value
	// unless member lookup proves they are field accesses.
	ReceiverUses map[Span][]Span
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
	Span         Span // full property assignment, including its initializer
	Key          Span // source of the property, independent of its value expression
	Value        Span
	Declaration  int // -1 for a value without a member declaration
	AfterSpreads int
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
	_, ok := v.Values[site]
	return ok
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

// ValueExpr records an operand supplied by an adapter. Source identities
// survive rebinding. Inferred types and type modifiers belong to Type.
// +link=component://docs/ir.md
type ValueExpr struct {
	Op              ValueOp
	Input           Span
	Selector        Span // member token, separate from the receiver operand
	Name, Qualifier string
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
	ConstructedType
	ValueName
	AliasValue
	FunctionType
	ObjectValue
	MemberValue
	CallResult
	MethodResult
)
