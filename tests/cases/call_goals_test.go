package cases

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

func (c goalCase) checkCalls(ctx context.Context, t *testing.T, goal analysis.Goal, subject string, extraRoots, reads []string, checkReport func(*testing.T, analysis.Report)) {
	direction, edges := "Callees", (*cg.Graph).RelationsFrom
	if goal == analysis.Callers {
		direction, edges = "Callers", (*cg.Graph).RelationsTo
	}
	for _, size := range []int{1, 2} {
		t.Run(fmt.Sprintf("%s/%s/batch-%d", direction, subject, size), func(t *testing.T) {
			n := symbol(t, c.full, subject)
			if n.NameLocation == nil || len(reads) == 0 {
				t.Fatal("expected a declaration name and explicit reads")
			}
			root := analysis.SymbolRoot(n.NameLocation.Path, n.NameLocation.StartByte)
			roots := []analysis.Root{root}
			for _, path := range extraRoots {
				roots = append(roots, analysis.DocumentRoot(path))
			}
			history, r, gotReads := c.stream(ctx, t, analysis.Request{Goal: goal, Roots: roots, InitialBatchSize: size}, n.ID)
			if r.SubjectID != n.ID {
				t.Fatalf("subject=%s want=%s", r.SubjectID, n.ID)
			}
			if size == 1 && !slices.Equal(gotReads, reads) {
				t.Errorf("read %v, want %v", gotReads, reads)
			}
			checkReport(t, r)
			g := history[len(history)-1]
			got, expected := edges(g, r.SubjectID, cg.Calls), edges(c.full, n.ID, cg.Calls)
			if !reflect.DeepEqual(got, expected) {
				t.Errorf("calls=%+v, full=%+v", got, expected)
			}
		})
	}
}

func (want calleeSpec) checkReport(t *testing.T, r analysis.Report) {
	t.Helper()
	if want.Gaps != nil {
		var got []string
		for _, d := range r.GapsFor(r.SubjectID) {
			got = append(got, d.Code)
		}
		if !slices.Equal(got, want.Gaps) {
			t.Errorf("gaps for %s: %v, want %v", want.Source, got, want.Gaps)
		}
	}
	checkCallCoverage(t, r, want.MissedCalls, want.DeferredImports, want.MissingImports)
}

func (want callerSpec) checkReport(t *testing.T, r analysis.Report) {
	t.Helper()
	if !slices.Equal(r.Documents, want.Documents) {
		t.Errorf("compiled %v, want %v", r.Documents, want.Documents)
	}
	checkCallCoverage(t, r, want.MissedCalls, want.DeferredImports, want.MissingImports)
}

func checkCallCoverage(t *testing.T, r analysis.Report, missed *int, deferred, missing []string) {
	t.Helper()
	coverage := r.Coverage()
	if missed != nil && coverage.Missed != *missed {
		t.Errorf("missed calls=%d, want %d", coverage.Missed, *missed)
	}
	if deferred != nil || missing != nil {
		if coverage.DeferredImports != len(deferred) {
			t.Errorf("deferred import count=%d, want %d", coverage.DeferredImports, len(deferred))
		}
		var skipped, absent []string
		for _, d := range r.Remarks.Analysis {
			if d.Code == "unresolved_import" && d.DeferredImport != "" {
				skipped = append(skipped, d.DeferredImport)
			}
		}
		for _, d := range r.Diagnostics {
			if d.Code == "unresolved_import" {
				absent = append(absent, d.Message)
			}
		}
		if !slices.Equal(skipped, deferred) || !slices.Equal(absent, missing) {
			t.Errorf("deferred imports %v, want %v; missing imports %v, want %v", skipped, deferred, absent, missing)
		}
	}
}
