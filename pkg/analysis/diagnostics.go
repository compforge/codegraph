package analysis

import (
	"cmp"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// Remarks describe successful resolutions, missed bindings and known
// analysis boundaries. Passed details are available on demand from SemanticIR.
// +link=component://docs/analysis.md#分析备注
type Remarks struct {
	Passed   int              `json:"passed"`
	Missed   []pkg.Diagnostic `json:"missed,omitempty"`
	Analysis []pkg.Diagnostic `json:"analysis,omitempty"`
}

// +spec=An unresolved receiver is a missed binding even when the enclosing
// call is dynamic. Only positive boundary evidence explains a dynamic use.
// +link=component://docs/analysis.md#分析备注
func (r *GraphReport) RecordGap(d pkg.Diagnostic) {
	if d.DeferredImport != "" {
		r.Remarks.Analysis = append(r.Remarks.Analysis, d)
		return
	}
	switch d.Category() {
	case pkg.DiagnosticExternal, pkg.DiagnosticDynamic:
		r.Remarks.Analysis = append(r.Remarks.Analysis, d)
	case pkg.DiagnosticEnvironment, pkg.DiagnosticUnsupported:
		r.Diagnostics = append(r.Diagnostics, d)
	default:
		switch d.Code {
		case "unresolved_reference", "unresolved_call", "dynamic_call", "dynamic_reference",
			"unresolved_resource", "unresolved_type_relation", "unresolved_import_binding", "unresolved_export", "unresolved_receiver":
			r.Remarks.Missed = append(r.Remarks.Missed, d)
		default:
			r.Diagnostics = append(r.Diagnostics, d)
		}
	}
}

func compareDiagnostic(a, b pkg.Diagnostic) int {
	return cmp.Or(
		cmp.Compare(a.Location.Path, b.Location.Path),
		cmp.Compare(a.Location.StartByte, b.Location.StartByte),
		cmp.Compare(a.Code, b.Code),
		cmp.Compare(a.Message, b.Message),
		cmp.Compare(a.Location.EndByte, b.Location.EndByte),
		cmp.Compare(a.Reason, b.Reason),
		cmp.Compare(a.Relation, b.Relation),
		cmp.Compare(a.ImportFailure, b.ImportFailure),
		cmp.Compare(a.OwnerID, b.OwnerID),
	)
}

// SortFindings orders each channel independently for reproducible publication.
func (r *GraphReport) SortFindings() {
	for _, records := range [][]pkg.Diagnostic{r.Diagnostics, r.Remarks.Missed, r.Remarks.Analysis} {
		slices.SortFunc(records, compareDiagnostic)
	}
}

// Gaps returns all localized diagnostic and remark records in source order.
// Verifiers use this view to distinguish explained gaps from silent misses.
func (r GraphReport) Gaps() []pkg.Diagnostic {
	gaps := slices.Concat(r.Diagnostics, r.Remarks.Missed, r.Remarks.Analysis)
	slices.SortFunc(gaps, compareDiagnostic)
	return gaps
}

// GapsFor returns directly owned diagnostics and remarks in source order.
// For Callees use report.SubjectID. Incoming calls originate in other
// declarations, so this cannot measure Callers coverage.
func (r GraphReport) GapsFor(ownerID string) []pkg.Diagnostic {
	if ownerID == "" {
		return nil
	}
	var gaps []pkg.Diagnostic
	for _, records := range [][]pkg.Diagnostic{r.Diagnostics, r.Remarks.Missed, r.Remarks.Analysis} {
		for i := range records {
			if records[i].OwnerID == ownerID {
				gaps = append(gaps, records[i])
			}
		}
	}
	slices.SortFunc(gaps, compareDiagnostic)
	return gaps
}

// DiagnosticCounts excludes analysis remarks and counts each diagnostic once at its
// source location. The returned map is independent of the report.
func (r GraphReport) DiagnosticCounts() map[pkg.DiagnosticCategory]int {
	counts := map[pkg.DiagnosticCategory]int{
		pkg.DiagnosticInternal: 0, pkg.DiagnosticExternal: 0, pkg.DiagnosticEnvironment: 0,
		pkg.DiagnosticDynamic: 0, pkg.DiagnosticUnsupported: 0, pkg.DiagnosticUnknown: 0,
	}
	for _, d := range r.Diagnostics {
		counts[d.Category()]++
	}
	return counts
}
