package evaluation_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

// +spec=Attribute a diagnostic only to the same operation at the exact UTF-8 range.
// +link=component://docs/verifier/corpus.md#诊断归因
func diagnosticGroup(o *oracle.Snapshot, d cg.Diagnostic) string {
	id := location(d.Location).Key()
	var use oracle.Occurrence
	var found bool
	switch d.Code {
	case "dynamic_call", "unresolved_call":
		use, found = o.Calls[id]
	case "unresolved_reference", "dynamic_reference":
		use, found = o.References[id]
	}
	scope := "unassessed"
	if found {
		scope = use.Scope
		if scope == "" {
			scope = "unknown"
			if target, ok := o.Declarations[use.Target]; ok && use.Class == "internal" {
				scope = "cross_document"
				if target.Span.Path == use.Site.Path {
					scope = "same_document"
				}
			} else if use.Class == "external" {
				scope = "external"
			}
		}
		if use.Signature != "" && (scope == "cross_document" || scope == "same_document") {
			scope += "/" + use.Signature
		}
	}
	parts := []string{d.Code}
	if d.Reason != "" {
		parts = append(parts, d.Reason)
	}
	// Keep the independent comparison stable when the subject gains
	// resolution metadata or changes its own origin classification.
	return strings.Join(append(parts, scope), "/")
}

type evaluationDelta struct {
	Diagnostics map[string]int               `json:"diagnosticGroups"`
	Levels      map[analysis.Level]levelWork `json:"levels,omitempty"`
}

// Only compare after the baseline identity checks. Time and diagnostics are
// observations; missing dependencies and wrong targets determine regressions.
func changes(base, current runReport) *evaluationDelta {
	delta := &evaluationDelta{Diagnostics: map[string]int{}}
	for k, n := range current.Evaluation.DiagnosticGroups {
		delta.Diagnostics[k] = n
	}
	for k, n := range base.Evaluation.DiagnosticGroups {
		delta.Diagnostics[k] -= n
	}
	maps.DeleteFunc(delta.Diagnostics, func(_ string, n int) bool { return n == 0 })
	if base.Projection != nil && current.Projection != nil {
		delta.Levels = map[analysis.Level]levelWork{}
		for level, now := range current.Projection.Levels {
			if old, ok := base.Projection.Levels[level]; ok {
				delta.Levels[level] = levelWork{Uses: now.Uses - old.Uses, FlowSteps: now.FlowSteps - old.FlowSteps, TypeSteps: now.TypeSteps - old.TypeSteps, StageMicros: now.StageMicros - old.StageMicros, Nodes: now.Nodes - old.Nodes, Relations: now.Relations - old.Relations}
			}
		}
	}
	return delta
}

func renderDiagnostics(b *strings.Builder, e *evaluation, delta *evaluationDelta) {
	if len(e.Remarks) > 0 {
		fmt.Fprintf(b, "Analysis remarks — %d passed, %d missed, %d analysis.\n\n", e.Remarks["passed"], e.Remarks["missed"], e.Remarks["analysis"])
	}
	if len(e.Resolutions) > 0 {
		b.WriteString("| Origin | Resolution | Semantic uses | With cross-document targets |\n|---|---|---:|---:|\n")
		for _, r := range e.Resolutions {
			fmt.Fprintf(b, "| %s | %s | %d | %d |\n", r.Origin, r.Status, r.Count, r.CrossDocument)
		}
		b.WriteString("\n")
	}
	if len(e.DiagnosticCategories) > 0 {
		b.WriteString("| Diagnostic category | Count |\n|---|---:|\n")
		for _, category := range slices.Sorted(maps.Keys(e.DiagnosticCategories)) {
			fmt.Fprintf(b, "| %s | %d |\n", category, e.DiagnosticCategories[category])
		}
		b.WriteString("\n")
	}
	groups := map[string]int{}
	maps.Copy(groups, e.DiagnosticGroups)
	if delta != nil {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			if c, ok := delta.Levels[level]; ok {
				fmt.Fprintf(b, "%s change in work, flow %+d, type %+d, stages %+.2f ms.\n\n", level, c.FlowSteps, c.TypeSteps, float64(c.StageMicros)/1000)
			}
		}
		for k := range delta.Diagnostics {
			groups[k] = e.DiagnosticGroups[k]
		}
	}
	if len(groups) == 0 {
		return
	}
	b.WriteString("| Gap / reason / oracle scope | Count | Change |\n|---|---:|---:|\n")
	for _, k := range slices.Sorted(maps.Keys(groups)) {
		diff := "—"
		if delta != nil {
			diff = fmt.Sprintf("%+d", delta.Diagnostics[k])
		}
		fmt.Fprintf(b, "| %s | %d | %s |\n", k, groups[k], diff)
	}
	b.WriteString("\n")
}

func TestDiagnosticAttribution(t *testing.T) {
	at := oracle.Site{Path: "src.ts", Start: 3, End: 8}
	o := &oracle.Snapshot{Calls: map[string]oracle.Occurrence{at.Key(): {Scope: "cross_document", Signature: "signature"}}, References: map[string]oracle.Occurrence{at.Key(): {Scope: "builtin"}}}
	d := cg.Diagnostic{Code: "dynamic_call", Location: cg.Location{Path: at.Path, StartByte: at.Start, EndByte: at.End}, Resolution: cg.Resolution{Origin: cg.OriginUnknown, Status: cg.StatusDynamic}}
	k := diagnosticGroup(o, d)
	if k != "dynamic_call/cross_document/signature" {
		t.Fatal(k)
	}
	d.Resolution = cg.Resolution{}
	if diagnosticGroup(o, d) != k {
		t.Fatal("resolution metadata changed independent attribution")
	}
	d.Code, d.Reason = "dynamic_reference", "dynamic_receiver"
	if group := diagnosticGroup(o, d); group != "dynamic_reference/dynamic_receiver/builtin" {
		t.Fatal(group)
	}
	d.Location.EndByte++
	if !strings.HasSuffix(diagnosticGroup(o, d), "/unassessed") {
		t.Fatal(d)
	}
	before := runReport{Evaluation: &evaluation{DiagnosticGroups: map[string]int{k: 3}}}
	after := runReport{Evaluation: &evaluation{DiagnosticGroups: map[string]int{"unknown": 1}}}
	delta := changes(before, after)
	if delta.Diagnostics[k] != -3 || delta.Diagnostics["unknown"] != 1 {
		t.Fatal(delta)
	}
}
