package analysis

import (
	"maps"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

func TestDiagnosticCounts(t *testing.T) {
	r := GraphReport{Diagnostics: []pkg.Diagnostic{
		{Resolution: pkg.Resolution{Origin: pkg.OriginRepository, Status: pkg.StatusAmbiguous}},
		{Resolution: pkg.Resolution{Origin: pkg.OriginExternal}},
		{Resolution: pkg.Resolution{Origin: pkg.OriginBuiltin}},
		{Resolution: pkg.Resolution{Status: pkg.StatusUnsupported}},
		{Code: "excluded_material"},
		{Code: "dynamic_call", Resolution: pkg.Resolution{Status: pkg.StatusDynamic}, Reason: "receiver_type_unknown"},
		{Code: "unresolved_reference", Reason: "import_target_unknown"},
		{Code: "future_gap", Message: "node:fs"},
	}}
	want := map[pkg.DiagnosticCategory]int{
		pkg.DiagnosticInternal: 1, pkg.DiagnosticExternal: 2, pkg.DiagnosticUnsupported: 1,
		pkg.DiagnosticEnvironment: 1, pkg.DiagnosticUnknown: 3, pkg.DiagnosticDynamic: 0,
	}
	if got := r.DiagnosticCounts(); !maps.Equal(got, want) {
		t.Fatalf("counts %v, want %v", got, want)
	}
}

func TestGapChannels(t *testing.T) {
	var report GraphReport
	for _, d := range []pkg.Diagnostic{
		{Code: "unresolved_import", ImportFailure: "module_not_loaded"},
		{Code: "parse_error"},
		{Code: "unsupported_declaration", Resolution: pkg.Resolution{Status: pkg.StatusUnsupported}},
		{Code: "context_limit"},
		{Code: "dynamic_call", Reason: "receiver_type_unknown", Resolution: pkg.Resolution{Status: pkg.StatusDynamic}},
		{Code: "unresolved_import_binding", ImportFailure: "external_reexport"},
		{Code: "unresolved_import", ImportFailure: "dynamic_specifier"},
	} {
		report.RecordGap(d)
	}
	if len(report.Diagnostics) != 4 || len(report.Remarks.Missed) != 1 || report.Remarks.Missed[0].Reason != "receiver_type_unknown" || len(report.Remarks.Analysis) != 2 || len(report.Gaps()) != 7 {
		t.Fatalf("unexpected partition: %+v", report)
	}
	if counts := report.DiagnosticCounts(); counts[pkg.DiagnosticExternal]+counts[pkg.DiagnosticDynamic] != 0 {
		t.Fatal(counts)
	}
}

// +case=All three channels retain independent findings at a shared source span.
func TestGapsFor(t *testing.T) {
	r := GraphReport{
		Diagnostics: []pkg.Diagnostic{{Code: "parse_error"}, {OwnerID: "run", Code: "unresolved_import"}},
		Remarks: Remarks{
			Missed:   []pkg.Diagnostic{{OwnerID: "inner", Code: "unresolved_call"}, {OwnerID: "run", Code: "unresolved_call"}},
			Analysis: []pkg.Diagnostic{{OwnerID: "run", Code: "dynamic_call"}},
		},
	}
	got := r.GapsFor("run")
	if len(got) != 3 || got[0].Code != "dynamic_call" || got[1].Code != "unresolved_call" || got[2].Code != "unresolved_import" {
		t.Fatalf("owned gaps: %+v", got)
	}
	got[0].Code = ""
	if len(r.Gaps()) != 5 || len(r.GapsFor("")) != 0 || len(r.GapsFor("absent")) != 0 || r.Remarks.Analysis[0].Code == "" {
		t.Fatalf("report: %+v", r)
	}
}
