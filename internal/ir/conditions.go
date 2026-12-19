package ir

type PredicateKind uint8

const (
	InstanceOf PredicateKind = iota + 1
	LiteralMatch
	Truthiness
	PropertyPresence
	ArrayCheck
	NullishCheck
)

// Nullability describes which runtime alternatives a path permits.
// It is independent of the type inferred for that load.
type Nullability uint8

const (
	MayBeNull Nullability = 1 << iota
	MayBeUndefined
	MayBePresent
	Nullish        = MayBeNull | MayBeUndefined
	AnyNullability = Nullish | MayBePresent
)

// LiteralSet contains alternatives for one member. The solver only
// publishes immutable sets so that snapshots can share them across edges.
type LiteralSet map[Literal]struct{}

// Predicate is a signed statement about one lexical binding. Path selects
// a nested receiver. Class is the bound operand, not the tested value.
type Predicate struct {
	Kind         PredicateKind
	Positive     bool
	Path, Member string
	Values       LiteralSet
	Nullability  Nullability
	Class        *Type
}

// FlowCondition is the immutable conjunction known at a particular load.
type FlowCondition []Predicate

func (g *Graph) RecordConditions(path string, conditions map[Span]FlowCondition) {
	g.Conditions[path] = conditions
	g.proofs += len(conditions)
}
