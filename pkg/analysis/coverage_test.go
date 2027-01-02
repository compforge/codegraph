package analysis

import (
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Changing direction changes the scope of semantic findings. Missing
// inputs and skipped imports remain visible even for a clean declaration.
// +link=component://docs/analysis.md#目标覆盖范围
func TestGoalCoverage(t *testing.T) {
	r := Report{Status: Complete, SubjectID: "run"}
	r.Analysis.Level = O2
	r.Documents = []string{"main.ts"}
	dynamic := pkg.Resolution{Status: pkg.StatusDynamic}
	external := pkg.Resolution{Origin: pkg.OriginExternal}
	for _, d := range []pkg.Diagnostic{
		{Code: "unresolved_import", ImportFailure: "module_not_loaded"},
		{Code: "unresolved_import", DeferredImport: "./db"},
		{Code: "unresolved_import_binding", DeferredImport: "./db"},
		{Code: "unresolved_call", Relation: pkg.Calls, OwnerID: "other", DeferredImport: "./db"},
		{Code: "unresolved_reference", Relation: pkg.Reads, OwnerID: "run"},
		{Code: "unresolved_call", Relation: pkg.Calls, OwnerID: "other"},
		{Code: "dynamic_call", Relation: pkg.Calls, OwnerID: "run", Resolution: dynamic, Reason: "receiver_type_unknown"},
		{Code: "dynamic_call", Relation: pkg.Calls, OwnerID: "run", Resolution: dynamic},
		{Code: "dynamic_reference", Relation: pkg.Reads, OwnerID: "run", Resolution: dynamic},
		{Code: "unresolved_call", Relation: pkg.Calls, Resolution: external},
	} {
		r.RecordGap(d)
	}
	for _, tc := range []struct {
		goal                      Goal
		missed, dynamic, external int
	}{
		{Callees, 1, 1, 0},
		{Callers, 2, 1, 1},
		{RootsOnly, 3, 2, 1},
		{All, 3, 2, 1},
		{Dependencies, 3, 2, 1},
	} {
		r.Goal = tc.goal
		want := Coverage{Goal: tc.goal, Status: Complete, Level: O2, Documents: 1,
			Diagnostics: 1, DeferredImports: 1, Missed: tc.missed, Dynamic: tc.dynamic, External: tc.external}
		if got := r.Coverage(); got != want {
			t.Errorf("coverage=%+v, want %+v", got, want)
		}
	}
}

// +case=An unindexed document can already be waiting for publication.
// A retained coverage value stays independent of later report edits.
// +link=component://docs/analysis.md#目标覆盖范围
func TestPartialCoverage(t *testing.T) {
	r := Report{Goal: Callers, Status: Partial, Pending: []string{"app.ts"}, Unindexed: []string{"app.ts", "lib.ts"}}
	c := r.Coverage()
	r.Pending = nil
	r.Unindexed = nil
	r.Status = Complete
	if c.Pending != 1 || c.Unindexed != 2 || c.Status != Partial {
		t.Fatalf("partial coverage=%+v", c)
	}
	if got := r.Coverage(); got.Pending != 0 || got.Unindexed != 0 || got.Status != Complete {
		t.Fatalf("completed coverage=%+v", got)
	}
}
