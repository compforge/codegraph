package ir

import (
	"slices"
)

// ValueFlow retains file-local operands and writes independently of the
// types or member selections a compiler proves for a single snapshot.
// +link=component://docs/ir/README.md#表达式值类型与绑定
type ValueFlow struct {
	// Syntax holds detached operand evidence interpreted only by its adapter.
	Syntax Extension
	// FunctionLiterals identifies the declaration owning an expression body.
	FunctionLiterals map[Span]int
	// WriteSources maps a store to the expression evaluated at that write.
	WriteSources map[Span]Span
	Values       map[Span]ValueExpr
	// Alternatives retains every possible operand of a conditional expression.
	Alternatives map[Span][]Span
	// MemberWrites identifies assignment targets. MemberRoots normalizes
	// stable object aliases to one allocation or parameter entry per body.
	MemberWrites map[Span]MemberStore
	MemberRoots  map[Span]Span
	// Origins maps stable arguments and right-hand sides to their
	// allocation or parameter entry, without exposing SDK objects.
	Origins map[Span]ObjectOrigin
	// MemberPaths retains the reads used to normalize a nested receiver.
	MemberPaths map[Span]MemberPath
	// Evaluations orders member reads and call effects within one execution.
	// Only reads known to occur once on a fresh receiver can precede effects.
	Evaluations map[Span]Evaluation
	// Reassigned marks binding name sites with a write beyond their declaration.
	Reassigned map[Span]bool
	// Captured stores can run outside the defining control flow.
	CapturedWrites map[Span]bool
	Static         map[Span]bool
	// ResultAnnotations maps a function name to its declared result operand.
	// The operand retains its own lookup site in the definition scope.
	ResultAnnotations map[Span]ValueExpr
	// ParameterSites preserves the entry definitions in positional order.
	// Unmodeled patterns occupy their slot without supplying an identity.
	ParameterSites map[Span][]Span
	// FixedArity requires a one-to-one positional match for modeled signatures.
	FixedArity bool
	// Arguments keeps complete positional operands. Prefixes before
	// a spread can supply write effects but cannot prove invocation.
	Arguments      map[Span][]Span
	SpreadPrefixes map[Span][]Span
	// CallbackNames identifies function operands for the callables pass.
	CallbackNames []Span
	// Literals retain property operands separately from declared object types.
	Literals map[Span]ObjectLiteral
	// ReceiverUses lists selectors which can take the address of a value
	// unless member lookup proves they are field accesses.
	ReceiverUses map[Span][]Span
}

type ObjectOrigin struct {
	Root Span
	Read Span
}

// CopyOrigin propagates an object or a member read. Copying an unknown
// source must also invalidate a previously known destination.
// +link=component://docs/compiler/analysis.md#成员值流
func (v *ValueFlow) CopyOrigin(dst, src Span) {
	if origin := v.Origins[src]; origin != (ObjectOrigin{}) {
		v.Origins[dst] = origin
	} else {
		delete(v.Origins, dst)
	}
}

type MemberStore struct {
	Setter bool // A sole unconditional assignment between simple parameters.
	// ConstructedClass owns a constructor's write through this. PrototypeOf
	// names the class-valued operand of an explicit prototype write.
	ConstructedClass Ref
	PrototypeOf      Span
}

type MemberPath struct {
	Store       Span // Candidate straight-line assignment supplying this object.
	Receiver    Span // Read that supplied the receiver, including through aliases.
	Initializer Span // An earlier member read stored in the literal field.
}

type Evaluation struct {
	Body      Span
	Ordinal   int
	Direct    bool // Unconditional expression statement in the body.
	Forwarder bool // Sole direct call passing parameters in a synchronous body.
}

// ObjectLiteral keeps written keys and their source ranges. The adapter
// decides whether an initializer establishes the value of a field.
type ObjectLiteral struct {
	Shape  Extension
	Fields map[string]ObjectField
}

type ObjectField struct {
	Span  Span // full property assignment, including its initializer
	Key   Span
	Value Span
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
// +link=component://docs/compiler/analysis.md#局部值流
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
// +link=component://docs/compiler/analysis.md#类型求值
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
// +link=component://docs/ir/README.md
type ValueExpr struct {
	Op              ValueOp
	LocalScalar     bool // A same-body name read consumed only by a scalar operation.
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
	ValueName
	AliasValue
	FunctionType
	ObjectValue
	MemberValue
	CallResult
	MethodResult
)

// Keep operands shared by direct and resumed resolution. Detach inference
// syntax without clearing anything owned by an extraction cache.
func resolutionValues(v *ValueFlow) *ValueFlow {
	if v == nil {
		return nil
	}
	out := *v
	out.Syntax = nil
	out.ResultAnnotations = nil // Inference has already selected the members.
	if v.Literals != nil {
		out.Literals = make(map[Span]ObjectLiteral, len(v.Literals))
		for at, literal := range v.Literals {
			out.Literals[at] = ObjectLiteral{Fields: literal.Fields}
		}
	}
	return &out
}
