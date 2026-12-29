package ir

// InstanceTest is a signed class test at a specific use. Only a bound
// class can contribute a fact to a flow condition.
type InstanceTest struct {
	Positive bool
	Target   *Type
}

// FlowCondition contains the tests common to all paths reaching a load.
type FlowCondition []InstanceTest

func (g *Graph) RecordConditions(path string, conditions map[Span]FlowCondition) {
	g.Preparation.Conditions[path] = conditions
	g.proofs += len(conditions)
}
