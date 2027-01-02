package analysis

import "github.com/compforge/codegraph/pkg"

// Coverage summarizes the evidence available for one goal at one publication.
// Counts describe findings, not missing edges or a fraction of all possible calls.
// +link=component://docs/analysis.md#目标覆盖范围
type Coverage struct {
	Goal   Goal   `json:"goal"`
	Status Status `json:"status"`
	Level  Level  `json:"level"`

	// Pending and Unindexed may overlap. Documents counts published paths.
	Documents int `json:"documents"`
	Pending   int `json:"pending"`
	Unindexed int `json:"unindexed"`

	// Diagnostics and deferred import sites apply to the whole publication.
	Diagnostics     int `json:"diagnostics"`
	DeferredImports int `json:"deferredImports"`

	// Missed, Dynamic and External count goal-relevant remarks.
	Missed   int `json:"missed"`
	Dynamic  int `json:"dynamic"`
	External int `json:"external"`
}

// Coverage derives a summary without copying, sorting or retaining findings.
// Complete means discovery finished. Input diagnostics and semantic misses
// can remain, and O0 does not attempt binding.
// +link=component://docs/analysis.md#目标覆盖范围
func (r Report) Coverage() Coverage {
	c := Coverage{
		Goal: r.Goal, Status: r.Status, Level: r.Analysis.Level,
		Documents: len(r.Documents), Pending: len(r.Pending), Unindexed: len(r.Unindexed),
		Diagnostics: len(r.Diagnostics),
	}
	for i := range r.Remarks.Missed {
		if r.includesRemark(&r.Remarks.Missed[i]) {
			c.Missed++
		}
	}
	for i := range r.Remarks.Analysis {
		d := &r.Remarks.Analysis[i]
		// An import, its bindings and its uses can all cite the same deferral.
		if d.DeferredImport != "" {
			if d.Code == "unresolved_import" {
				c.DeferredImports++
			}
			continue
		}
		if !r.includesRemark(d) {
			continue
		}
		switch d.Category() {
		case pkg.DiagnosticDynamic:
			c.Dynamic++
		case pkg.DiagnosticExternal:
			c.External++
		}
	}
	return c
}

// +spec=Unresolved incoming calls have no proven target. Restrict only
// outgoing calls by declaration owner. Document goals cover all remarks.
// +link=component://docs/analysis.md#目标覆盖范围
func (r *Report) includesRemark(d *pkg.Diagnostic) bool {
	switch r.Goal {
	case Callees:
		return d.Relation == pkg.Calls && r.SubjectID != "" && d.OwnerID == r.SubjectID
	case Callers:
		return d.Relation == pkg.Calls
	default:
		return true
	}
}
