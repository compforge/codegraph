package codegraph

import (
	"fmt"
	"runtime"
)

// ResourcePolicy bounds a build independently of its analysis level.
// Zero values select finite defaults. Limits are ceilings, not reservations.
// +link=component://docs/analysis.md#构建预算
type ResourcePolicy struct {
	// Concurrency bounds parallel document extraction. One extracts serially.
	Concurrency int
	Analysis    AnalysisLimits
	// Publication limits. MaxEvidence also bounds external resolution inputs.
	MaxNodes, MaxRelations, MaxEvidence int
}

// Resolve returns a validated policy with all defaults made explicit.
func (p ResourcePolicy) Resolve() (ResourcePolicy, error) {
	l := &p.Analysis
	for _, limit := range []struct {
		value    *int
		fallback int
	}{
		{&p.Concurrency, min(runtime.GOMAXPROCS(0), 4)},
		{&p.MaxNodes, 50000},
		{&p.MaxRelations, 100000},
		{&p.MaxEvidence, 1000000},
		{&l.Entities, 250000},
		{&l.RawUses, 4000000},
		{&l.Uses, 1000000},
		{&l.Relations, 1000000},
		{&l.Evidence, 2000000},
		{&l.TypeSteps, 4000000},
		{&l.FlowSteps, 4000000},
		{&l.SelectionSteps, 10000000},
	} {
		if *limit.value < 0 {
			return ResourcePolicy{}, fmt.Errorf("resource limits must not be negative")
		}
		if *limit.value == 0 {
			*limit.value = limit.fallback
		}
	}
	return p, nil
}

// AnalysisLimits bounds semantic work independently of the published graph.
// Zero values use finite defaults; Node/Relation budgets only charge publication.
// +spec=Omitting use nodes never removes the budget on their analysis.
// +link=component://docs/admission.md
type AnalysisLimits struct {
	Entities       int // Documents, declarations and language-owned synthetic entities.
	RawUses        int // All source-use records, including binding-only identifiers.
	Uses           int // Semantic candidates selected by the plan after scope filtering.
	Relations      int // Distinct internal relation occurrences.
	Evidence       int // Internal proofs; remaining capacity also bounds candidate expansion.
	TypeSteps      int // Expression and member analysis visits and candidates.
	FlowSteps      int // CFG transfers and propagation of definitions and type proofs.
	SelectionSteps int // Entity selection and bridge propagation work.
}
