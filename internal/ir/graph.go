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

// IncrementalState shares completed solutions between successive graphs of
// one append-only request. Its zero value selects independent compilation.
// +link=component://docs/resource.md#跨批次复用导出绑定
type IncrementalState struct {
	Modules  *ModuleCache
	Exports  *ExportSolution
	Reaching ReachingCache
}

func NewIncrementalState(mayAdmit func(string) bool) IncrementalState {
	return IncrementalState{
		Modules:  &ModuleCache{MayAdmit: mayAdmit},
		Exports:  &ExportSolution{},
		Reaching: make(ReachingCache),
	}
}

// Preparation holds local analysis state until all language passes and
// dependency preparation have finished. It never crosses a checkpoint.
type Preparation struct {
	InlineSummaries  map[SourceLocation]*FunctionSummary
	DeclarationBases map[Ref]string // Instance models supplied by external base constructors.
	ExportRules      []ExportRule
	MemberUses       map[string][]int // reference ordinals requiring type-directed selection
	// Reference ordinals omitted as standalone roots, still available as operands.
	OmittedMemberReads map[string]map[int]bool

	Incremental IncrementalState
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
// +spec=Incremental inputs are detached at the end of preparation. No partial graph is published.
// +link=component://docs/compiler/README.md
type Graph struct {
	Result
	Preparation      Preparation
	Classification   CallClassification
	Resolution       CallResolution
	OmittedReadCount int
	Plan             AnalysisPlan
	Scope            AnalysisScope
	FlowSteps        int
	Values           ValueGraph
	Selections       map[SourceLocation]Selection
	Calls            map[string][]CallSite
	Discovery        map[string]*DiscoveryInputs
	proofs           int
}

func NewGraph(scope AnalysisScope, limits Limits) *Graph {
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
			OmittedMemberReads: make(map[string]map[int]bool),
			MemberUses:         make(map[string][]int),
		},
		Resolution: CallResolution{
			Names: make(map[SourceLocation]NameBinding),
		},
		Selections: make(map[SourceLocation]Selection),
		Calls:      make(map[string][]CallSite),
	}
}

// +spec=Resolution reads the same summaries and operands on direct and
// resumed builds. Discard inference caches without resetting work counters.
// +link=component://docs/ir/README.md#事实的生命周期
func (g *Graph) FinishPreparation() {
	g.refreshBindings()
	for _, reads := range g.Preparation.OmittedMemberReads {
		g.OmittedReadCount += len(reads)
	}
	if !g.Plan.StructureOnly {
		for ref, n := range g.Index.Nodes {
			if n.signature != nil {
				n.signature = nil
				g.Index.Nodes[ref] = n
			}
		}
	}
	g.Preparation.Release()
	g.Values.known = nil
	g.Scope.Resolution = ResolutionContext{}
	g.Index.Resolution = ResolutionContext{}

	// A batch or extraction cache can own the original map and its slices.
	// Retain only the file tables read by resolution, verification and publication.
	files := make(map[string]Facts, len(g.Scope.Files))
	for path, f := range g.Scope.Files {
		if g.Plan.StructureOnly {
			f.Values = nil
		}
		files[path] = f.resolutionFacts()
	}
	g.Scope.Files, g.Index.Files = files, files
	if g.Plan.StructureOnly {
		g.FinishResolution()
		return
	}
	g.Resolution.documents = g.Index.documentIndex
}

// FinishResolution drops member lookup and dispatch inputs after the last
// call pass, verification and dump. Discovery reads the resolved call sites.
// +link=component://docs/ir/README.md#事实的生命周期
func (g *Graph) FinishResolution() {
	for ref, n := range g.Index.Nodes {
		if n.Summary != nil {
			n.Summary = nil
			g.Index.Nodes[ref] = n
		}
	}
	g.Selections = nil
	g.Resolution.Release()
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
