package ir

type PredicateKind uint8

const (
	InstanceOf PredicateKind = iota + 1
	LiteralEquality
	Truthiness
	PropertyPresence
)

// Predicate is a signed statement about one lexical binding. Path selects
// a nested receiver. Class is the bound operand, not the tested value.
type Predicate struct {
	Kind         PredicateKind
	Positive     bool
	Path, Member string
	Value        Literal
	Class        *Type
}

// FlowCondition is the immutable conjunction known at a particular load.
type FlowCondition []Predicate

func (g *Graph) RecordConditions(path string, conditions map[Span]FlowCondition) {
	g.Conditions[path] = conditions
	g.proofs += len(conditions)
}
