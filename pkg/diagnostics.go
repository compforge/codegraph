package pkg

import (
	"cmp"
	"slices"
)

// AnalysisRemarks describe successful resolutions, missed bindings and known
// analysis boundaries. Passed details are available on demand from SemanticIR.
// +link=component://docs/analysis.md#分析备注
type AnalysisRemarks struct {
	Passed   int          `json:"passed"`
	Missed   []Diagnostic `json:"missed,omitempty"`
	Analysis []Diagnostic `json:"analysis,omitempty"`
}

// +spec=An unresolved receiver is a missed binding even when the enclosing
// call is dynamic. Only positive boundary evidence explains a dynamic use.
// +link=component://docs/analysis.md#分析备注
func (r *AnalysisReport) RecordGap(d Diagnostic) {
	switch d.Category() {
	case DiagnosticExternal, DiagnosticDynamic:
		r.Remarks.Analysis = append(r.Remarks.Analysis, d)
	case DiagnosticEnvironment, DiagnosticUnsupported:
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

func compareDiagnostic(a, b Diagnostic) int {
	return cmp.Or(
		cmp.Compare(a.Location.Path, b.Location.Path),
		cmp.Compare(a.Location.StartByte, b.Location.StartByte),
		cmp.Compare(a.Code, b.Code),
		cmp.Compare(a.Message, b.Message),
		cmp.Compare(a.Location.EndByte, b.Location.EndByte),
		cmp.Compare(a.Reason, b.Reason),
		cmp.Compare(a.Relation, b.Relation),
		cmp.Compare(a.ImportFailure, b.ImportFailure),
	)
}

// SortFindings orders each channel independently for reproducible publication.
func (r *AnalysisReport) SortFindings() {
	for _, records := range [][]Diagnostic{r.Diagnostics, r.Remarks.Missed, r.Remarks.Analysis} {
		slices.SortFunc(records, compareDiagnostic)
	}
}

// Gaps returns all localized diagnostic and remark records in source order.
// Verifiers use this view to distinguish explained gaps from silent misses.
func (r AnalysisReport) Gaps() []Diagnostic {
	gaps := slices.Concat(r.Diagnostics, r.Remarks.Missed, r.Remarks.Analysis)
	slices.SortFunc(gaps, compareDiagnostic)
	return gaps
}

// DiagnosticCategory groups gaps by the strongest evidence available in this build.
type DiagnosticCategory string

const (
	DiagnosticInternal    DiagnosticCategory = "internal"
	DiagnosticExternal    DiagnosticCategory = "external"
	DiagnosticEnvironment DiagnosticCategory = "environment"
	DiagnosticDynamic     DiagnosticCategory = "dynamic"
	DiagnosticUnsupported DiagnosticCategory = "unsupported"
	DiagnosticUnknown     DiagnosticCategory = "unknown"
)

// Category identifies what to investigate. It does not certify a missing edge.
// +spec=An unresolved callee binding takes precedence over a dynamic dispatch fallback.
// +link=component://docs/analysis.md#诊断分类
func (d Diagnostic) Category() DiagnosticCategory {
	switch {
	case d.Status == StatusUnsupported || d.Code == "context_limit":
		return DiagnosticUnsupported
	case d.Origin.OutsideRepository() || d.ImportFailure == "external_reexport":
		return DiagnosticExternal
	case d.Origin == OriginRepository || d.ImportFailure == "export_not_bound":
		return DiagnosticInternal
	case d.ImportFailure == "dynamic_specifier":
		return DiagnosticDynamic
	case d.ImportFailure == "module_not_loaded":
		return DiagnosticEnvironment
	}
	switch d.Code {
	case "unresolved_import", "out_of_scope", "excluded_material", "conflicting_module_context", "resource_not_loaded":
		return DiagnosticEnvironment
	case "unresolved_receiver":
		return DiagnosticInternal
	}
	if d.Status == StatusDynamic && (d.Reason == "" || d.Reason == "dynamic_receiver") {
		return DiagnosticDynamic
	}
	return DiagnosticUnknown
}

// DiagnosticCounts excludes analysis remarks and counts each diagnostic once at its
// source location. The returned map is independent of the report.
func (r AnalysisReport) DiagnosticCounts() map[DiagnosticCategory]int {
	counts := map[DiagnosticCategory]int{
		DiagnosticInternal: 0, DiagnosticExternal: 0, DiagnosticEnvironment: 0,
		DiagnosticDynamic: 0, DiagnosticUnsupported: 0, DiagnosticUnknown: 0,
	}
	for _, d := range r.Diagnostics {
		counts[d.Category()]++
	}
	return counts
}
