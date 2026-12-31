// Package ir defines the facts, identities and derived relations of one compilation.
package ir

import (
	"maps"
	"slices"

	"github.com/compforge/codegraph/pkg/resource"
)

// Result contains the semantic facts exposed through View. It can be
// verified and loaded without creating any compiler working state.
// +link=component://docs/ir/README.md#事实的生命周期
type Result struct {
	Index            *Index
	Bindings         []ReferenceBinding
	Uses             map[string][]Use
	recordedFindings []Finding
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

// Graph starts with admitted documents. Declaration, binding and dispatch
// enrich their evidence before projection creates the public graph.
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

// NewSources starts a semantic graph with directories, documents and their
// extracted facts. The declaration pass extends this graph across solves.
// +link=component://docs/ir/README.md#事实的生命周期
func NewSources(scope AnalysisScope) *Graph {
	if scope.Files == nil {
		scope.Files = make(map[string]Facts)
	}
	scope.documentsByDir = make(map[string][]string)
	g := &Graph{Result: Result{Index: NewIndex(scope.Files)}, Scope: scope}
	for p, f := range scope.Files {
		g.registerDocument(p, f)
	}
	return g
}

// AddDocument admits one validated path before dependency discovery.
// +spec=Facts are stored once, keyed by the document reference's path.
// +link=component://docs/engine.md#按批次执行分析
func (g *Graph) AddDocument(f Facts) {
	if _, ok := g.Index.Files[f.Path]; ok {
		return
	}
	g.Index.Files[f.Path] = f
	g.Scope.Names = append(g.Scope.Names, f.Path)
	g.registerDocument(f.Path, f)
}

// ForkSources gives the compiler private tables. Only a completed source
// declaration pass contributes back to the growing graph. Admission
// and solves are serialized by the owner of the source graph.
// +link=component://docs/ir/README.md#事实的生命周期
func (g *Graph) ForkSources() *Graph {
	work := g.cloneSources()
	work.Index.source = g.Index
	return work
}

func (g *Graph) cloneSources() *Graph {
	scope := g.Scope
	scope.Names = slices.Clone(scope.Names)
	x := NewIndex(scope.Files)
	x.Nodes = maps.Clone(g.Index.Nodes)
	x.Roots = maps.Clone(g.Index.Roots)
	x.ModuleItems = maps.Clone(g.Index.ModuleItems)
	x.Gitlinks = maps.Clone(g.Index.Gitlinks)
	x.groups = maps.Clone(g.Index.groups)
	for owner, members := range g.Index.members {
		x.members[owner] = cloneMembership(members)
	}
	x.constructors = cloneMembership(g.Index.constructors)
	x.Edges = slices.Clone(g.Index.Edges)
	x.edgeIDs = maps.Clone(g.Index.edgeIDs)
	x.EvidenceCount = g.Index.EvidenceCount
	x.pendingDeclarations = slices.Clip(g.Index.pendingDeclarations)
	return &Graph{Result: Result{Index: x}, Scope: scope}
}

// Membership lists are append-only. Keep existing references shared while
// ensuring a solve can add members without writing into a sibling's storage.
func cloneMembership[K comparable](src map[K][]Ref) map[K][]Ref {
	dst := maps.Clone(src)
	for k, refs := range dst {
		dst[k] = slices.Clip(refs)
	}
	return dst
}

// StageSources also isolates the file table for transactional admission.
func (g *Graph) StageSources() *Graph {
	staged := g.cloneSources()
	staged.Scope.Resolution.Providers = g.Scope.Resolution.Providers.clone()
	staged.Scope.DocumentTags = maps.Clone(g.Scope.DocumentTags)
	staged.Scope.documentsByDir = maps.Clone(g.Scope.documentsByDir)
	for dir, paths := range staged.Scope.documentsByDir {
		staged.Scope.documentsByDir[dir] = slices.Clip(paths)
	}
	staged.Scope.Files = maps.Clone(g.Scope.Files)
	staged.Index.Files = staged.Scope.Files
	return staged
}

func NewGraph(scope AnalysisScope, limits Limits) *Graph {
	g := NewSources(scope)
	g.BeginAnalysis(limits)
	return g
}

// BeginAnalysis initializes solve-local tables after frontend preparation.
// The language adapter may have projected a private copy of the input facts.
func (g *Graph) BeginAnalysis(limits Limits) {
	x := g.Index
	x.Files = g.Scope.Files
	x.Resolution = g.Scope.Resolution
	x.setLimits(limits)
	g.Uses = make(map[string][]Use)
	g.Values = NewValueGraph(limits.TypeSteps)
	g.Preparation = Preparation{
		GuardFlows:         make(map[string]ControlFlow),
		Conditions:         make(map[string]map[Span]FlowCondition),
		Narrowed:           make(map[string]map[Span]Type),
		OmittedMemberReads: make(map[string]map[int]bool),
		MemberUses:         make(map[string][]int),
	}
	g.Resolution.Names = make(map[SourceLocation]NameBinding)
	g.Selections = make(map[SourceLocation]Selection)
	g.Calls = make(map[string][]CallSite)
}

// +spec=Resolution reads the same summaries and operands on direct and
// resumed builds. Discard inference caches without resetting work counters.
// +link=component://docs/ir/README.md#事实的生命周期
func (g *Graph) FinishPreparation() {
	g.refreshBindings()
	for _, rows := range g.Index.imports {
		for i := range rows {
			rows[i].match = nil
		}
	}
	g.Index.ModuleItems = nil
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
	g.Scope.documentsByDir = nil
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

// RecordFindings preserves discovery order. Use RecordUseFinding for a specific site.
func (g *Graph) RecordFindings(findings ...Finding) {
	g.recordedFindings = append(g.recordedFindings, findings...)
}

// RecordRelations installs a language pass's structural facts in the shared index.
func (g *Graph) RecordRelations(edges []EdgeProof, err error) error {
	if err != nil {
		return err
	}
	for _, edge := range edges {
		g.Index.AddEvidence(edge.Key, edge.Evidence)
		if err := g.Index.Err(); err != nil {
			return err
		}
	}
	return nil
}
