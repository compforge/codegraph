// Package ir defines the facts, identities and derived relations of one compilation.
package ir

import "github.com/compforge/codegraph/pkg/resource"

// Result contains the semantic facts exposed through View. It can be
// verified and loaded without creating any compiler working state.
// +link=component://docs/ir/README.md#事实的生命周期
type Result struct {
	Index    *Index
	Bindings []ReferenceBinding
	Uses     map[string][]Use
	Gaps     []Gap
}

// Preparation holds local analysis state until all language passes and
// dependency preparation have finished. It never crosses a checkpoint.
type Preparation struct {
	DeclarationBases map[Ref]string // Instance models supplied by external base constructors.
	ExportRules      []ExportRule
	MemberUses       map[string][]int // reference ordinals requiring type-directed selection
	Signatures       map[Ref]Signature
	// Reference ordinals omitted as standalone roots, still available as operands.
	OmittedMemberReads map[string]map[int]bool

	// Only guard-bearing CFGs outlive document-local definition analysis.
	GuardFlows map[string]ControlFlow
	Conditions map[string]map[Span]FlowCondition
	Narrowed   map[string]map[Span]Type
	// DynamicReceivers records use-site evidence for otherwise unbound selectors.
	DynamicReceivers map[SourceLocation]bool
	// PropertyReferences records declaration evidence for reads (including
	// callee tokens) and writes independently of dispatch.
	// These sources cannot select a runtime operand or a call target.
	PropertyReferences map[SourceLocation]Selection
}

var _ resource.Resource = (*Preparation)(nil)

func (p *Preparation) Release() {
	*p = Preparation{}
}

// Graph is the working IR for one build. Binding, classification and
// dispatch add facts to it before projection creates the public graph.
// +spec=Only detached file facts survive a rebuild. No partial graph is published.
// +link=component://docs/compiler/README.md
type Graph struct {
	Result
	Preparation Preparation
	// FunctionSummaries are keyed by document and declaration or callback span.
	// Dispatch needs reachable return operands, but no control-flow blocks.
	FunctionSummaries map[string]map[Span]FunctionSummary
	OmittedReadCount  int
	Plan              AnalysisPlan
	Scope             BuildScope
	Hierarchy         *TypeHierarchy
	Names             map[SourceLocation]NameBinding
	Callables         map[SourceLocation]CallableBinding
	FlowSteps         int
	Values            ValueGraph
	Selections        map[SourceLocation]Selection
	CallInputs        CallInputs
	Calls             map[string][]CallSite
	Conversions       map[SourceLocation]bool // proven type applications without a bindable callee token
	InterfaceDispatch InterfaceDispatch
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
		Scope:  scope,
		Values: NewValueGraph(limits.TypeSteps),
		Preparation: Preparation{
			GuardFlows:         make(map[string]ControlFlow),
			Conditions:         make(map[string]map[Span]FlowCondition),
			Narrowed:           make(map[string]map[Span]Type),
			Signatures:         make(map[Ref]Signature),
			OmittedMemberReads: make(map[string]map[int]bool),
			MemberUses:         make(map[string][]int),
		},
		FunctionSummaries: make(map[string]map[Span]FunctionSummary),
		Selections:        make(map[SourceLocation]Selection),
		Names:             make(map[SourceLocation]NameBinding),
		Calls:             make(map[string][]CallSite),
	}
}

// +spec=Resolution reads the same summaries and operands on direct and
// resumed builds. Discard inference caches without resetting work counters.
// +link=component://docs/ir/README.md#事实的生命周期
func (g *Graph) FinishPreparation() {
	for _, reads := range g.Preparation.OmittedMemberReads {
		g.OmittedReadCount += len(reads)
	}
	g.Preparation.Release()
	g.Values.known = nil
	g.Scope.Resolution = ResolutionContext{}
	g.Index.Resolution = ResolutionContext{}

	// A builder or extraction cache can own the original map and its slices.
	// Retain only the file tables read by resolution, verification and publication.
	files := make(map[string]Facts, len(g.Scope.Files))
	for path, f := range g.Scope.Files {
		files[path] = f.resolutionFacts()
	}
	g.Scope.Files, g.Index.Files = files, files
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
