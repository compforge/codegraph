// Package ir defines the facts, identities and derived relations of one compilation.
package ir

// Graph is the working IR for one build. Binding, classification and
// dispatch add facts to it before projection creates the public graph.
// +spec=Only detached file facts survive a rebuild. No partial graph is published.
// +link=component://docs/compiler.md
type Graph struct {
	Plan             AnalysisPlan
	Scope            BuildScope
	Index            *Index
	Hierarchy        *TypeHierarchy
	DeclarationBases map[Ref]string // Instance models supplied by external base constructors.
	ExportRules      []ExportRule
	Names            map[SourceLocation]NameBinding
	Callables        map[SourceLocation]CallableBinding
	MemberUses       map[string][]int // reference ordinals requiring type-directed selection
	Signatures       map[Ref]Signature
	// Reference ordinals omitted as standalone roots, still available as operands.
	OmittedMemberReads map[string]map[int]bool

	Flow       map[string]ControlFlow
	FlowSteps  int
	Conditions map[string]map[Span]FlowCondition
	Narrowed   map[string]map[Span]Type
	Values     ValueGraph
	Selections map[SourceLocation]Selection
	// PropertyReferences retains complete static alternatives for reads and writes only.
	// These sources cannot select a runtime operand or a call target.
	PropertyReferences map[SourceLocation]Selection
	Bindings           []ReferenceBinding
	CallPlans          []CallPlan
	GoCalls            GoCallInputs
	ModuleCalls        ModuleCallInputs
	Calls              map[string][]CallSite
	Conversions        map[SourceLocation]bool // proven type applications without a bindable callee token
	InterfaceDispatch  InterfaceDispatch
	// ParameterInputs indexes observed calls by the parameter's entry definition.
	ParameterInputs map[SourceLocation][]ArgumentBinding
	Discovery       map[string]*DiscoveryInputs
	Uses            map[string][]Use
	Gaps            []Gap
	proofs          int
	callees         map[SourceLocation]int
}

func NewGraph(scope BuildScope, limits Limits) *Graph {
	index := NewBoundedIndex(scope.Files, limits)
	index.Resolution = scope.Resolution
	return &Graph{
		Scope: scope, Index: index, Values: NewValueGraph(limits.TypeSteps),
		Flow: make(map[string]ControlFlow), Conditions: make(map[string]map[Span]FlowCondition),
		Narrowed:   make(map[string]map[Span]Type),
		Signatures: make(map[Ref]Signature), Selections: make(map[SourceLocation]Selection),
		OmittedMemberReads: make(map[string]map[int]bool),
		MemberUses:         make(map[string][]int), Names: make(map[SourceLocation]NameBinding),
		Calls: make(map[string][]CallSite), Uses: make(map[string][]Use),
	}
}

// RecordRelations installs a language pass's structural facts in the shared index.
func (g *Graph) RecordRelations(edges []Edge, gaps []Gap, err error) error {
	if err != nil {
		return err
	}
	for _, edge := range edges {
		g.Index.Add(edge)
		if err := g.Index.Err(); err != nil {
			return err
		}
	}
	g.Gaps = append(g.Gaps, gaps...)
	return nil
}
