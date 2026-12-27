package pkg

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
// +link=component://docs/build.md#诊断分类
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

// DiagnosticCounts counts each diagnostic once, including multiple gaps at one
// location. The returned map is independent of the report.
func (r BuildReport) DiagnosticCounts() map[DiagnosticCategory]int {
	counts := map[DiagnosticCategory]int{
		DiagnosticInternal: 0, DiagnosticExternal: 0, DiagnosticEnvironment: 0,
		DiagnosticDynamic: 0, DiagnosticUnsupported: 0, DiagnosticUnknown: 0,
	}
	for _, d := range r.Diagnostics {
		counts[d.Category()]++
	}
	return counts
}
