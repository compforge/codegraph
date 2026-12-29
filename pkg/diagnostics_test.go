package pkg

import (
	"maps"
	"testing"
)

func TestDiagnosticCounts(t *testing.T) {
	r := AnalysisReport{Diagnostics: []Diagnostic{
		{Resolution: Resolution{Origin: OriginRepository, Status: StatusAmbiguous}},
		{Resolution: Resolution{Origin: OriginExternal}},
		{Resolution: Resolution{Origin: OriginBuiltin}},
		{Resolution: Resolution{Status: StatusUnsupported}},
		{Code: "excluded_material"},
		{Code: "dynamic_call", Resolution: Resolution{Status: StatusDynamic}, Reason: "receiver_type_unknown"},
		{Code: "unresolved_reference", Reason: "import_target_unknown"},
		{Code: "future_gap", Message: "node:fs"},
	}}
	want := map[DiagnosticCategory]int{
		DiagnosticInternal: 1, DiagnosticExternal: 2, DiagnosticUnsupported: 1,
		DiagnosticEnvironment: 1, DiagnosticUnknown: 3, DiagnosticDynamic: 0,
	}
	if got := r.DiagnosticCounts(); !maps.Equal(got, want) {
		t.Fatalf("counts %v, want %v", got, want)
	}
}

func TestGapChannels(t *testing.T) {
	var report AnalysisReport
	for _, d := range []Diagnostic{
		{Code: "unresolved_import", ImportFailure: "module_not_loaded"},
		{Code: "parse_error"},
		{Code: "unsupported_declaration", Resolution: Resolution{Status: StatusUnsupported}},
		{Code: "context_limit"},
		{Code: "dynamic_call", Reason: "receiver_type_unknown", Resolution: Resolution{Status: StatusDynamic}},
		{Code: "unresolved_import_binding", ImportFailure: "external_reexport"},
		{Code: "unresolved_import", ImportFailure: "dynamic_specifier"},
	} {
		report.RecordGap(d)
	}
	if len(report.Diagnostics) != 4 || len(report.Remarks.Missed) != 1 || report.Remarks.Missed[0].Reason != "receiver_type_unknown" || len(report.Remarks.Analysis) != 2 || len(report.Gaps()) != 7 {
		t.Fatalf("unexpected partition: %+v", report)
	}
	if counts := report.DiagnosticCounts(); counts[DiagnosticExternal]+counts[DiagnosticDynamic] != 0 {
		t.Fatal(counts)
	}
}
