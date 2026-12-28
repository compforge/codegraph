// Package ir defines the facts, identities and derived relations of one compilation.
package ir

// Result contains the semantic facts exposed through View. It can be
// verified and loaded without creating any compiler working state.
// +link=component://docs/ir/README.md#事实的生命周期
type Result struct {
	Index    *Index
	Bindings []ReferenceBinding
	Uses     map[string][]Use
	Gaps     []Gap
}

// Graph is the working IR for one build. Binding, classification and
// dispatch add facts to it before projection creates the public graph.
// +spec=Only detached file facts survive a rebuild. No partial graph is published.
// +link=component://docs/compiler/README.md
type Graph struct {
	Result
	Plan             AnalysisPlan
	Scope            BuildScope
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
	// DynamicReceivers records use-site evidence for otherwise unbound selectors.
	DynamicReceivers map[SourceLocation]bool
	// PropertyReferences records declaration evidence for reads (including
	// callee tokens) and writes independently of dispatch.
	// These sources cannot select a runtime operand or a call target.
	PropertyReferences map[SourceLocation]Selection
	CallInputs         CallInputs
	Calls              map[string][]CallSite
	Conversions        map[SourceLocation]bool // proven type applications without a bindable callee token
	InterfaceDispatch  InterfaceDispatch
	// ParameterInputs indexes observed calls by the parameter's entry definition.
	ParameterInputs map[SourceLocation][]ArgumentBinding
	Discovery       map[string]*DiscoveryInputs
	proofs          int
	callees         map[SourceLocation]int
}

func NewGraph(scope BuildScope, limits Limits) *Graph {
	index := NewBoundedIndex(scope.Files, limits)
	index.Resolution = scope.Resolution
	return &Graph{
		Result: Result{Index: index, Uses: make(map[string][]Use)},
		Scope:  scope, Values: NewValueGraph(limits.TypeSteps),
		Flow: make(map[string]ControlFlow), Conditions: make(map[string]map[Span]FlowCondition),
		Narrowed:   make(map[string]map[Span]Type),
		Signatures: make(map[Ref]Signature), Selections: make(map[SourceLocation]Selection),
		OmittedMemberReads: make(map[string]map[int]bool),
		MemberUses:         make(map[string][]int), Names: make(map[SourceLocation]NameBinding),
		Calls: make(map[string][]CallSite),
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
