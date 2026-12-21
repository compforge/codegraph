package ir

type PredicateKind uint8

const (
	InstanceOf PredicateKind = iota + 1
	TypeTest
	Assertion // A declared type is guaranteed on normal return.
	LiteralMatch
	Truthiness
	PropertyPresence
	RuntimeCheck
)

// RuntimeKinds is the set of outer value categories allowed by a path.
// It is independent of the type inferred for that load.
type RuntimeKinds uint16

const (
	MayBeNull RuntimeKinds = 1 << iota
	MayBeUndefined
	MayBeNumber
	MayBeString
	MayBeBoolean
	MayBeBigInt
	MayBeSymbol
	MayBeArray
	MayBeObject
	MayBeFunction
	MayBePresent   = MayBeNumber | MayBeString | MayBeBoolean | MayBeBigInt | MayBeSymbol | MayBeArray | MayBeObject | MayBeFunction
	Nullish        = MayBeNull | MayBeUndefined
	AnyRuntimeKind = Nullish | MayBePresent
)

// LiteralSet contains alternatives for a binding or one member. The solver only
// publishes immutable sets so that snapshots can share them across edges.
type LiteralSet map[Literal]struct{}

// Predicate is a signed statement about one lexical binding. Path selects
// a nested receiver. Target holds the bound class or the type asserted by a predicate.
type Predicate struct {
	Kind         PredicateKind
	Positive     bool
	Path, Member string
	Values       LiteralSet
	Kinds        RuntimeKinds
	Target       *Type
}

// FlowCondition is the immutable conjunction known at a particular load.
type FlowCondition []Predicate

func (g *Graph) RecordConditions(path string, conditions map[Span]FlowCondition) {
	g.Conditions[path] = conditions
	g.proofs += len(conditions)
}
