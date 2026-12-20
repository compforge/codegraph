package pkg

import (
	"maps"
	"testing"
)

func TestDiagnosticCounts(t *testing.T) {
	r := BuildReport{Diagnostics: []Diagnostic{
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
