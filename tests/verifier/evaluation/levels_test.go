package evaluation_test

import (
	"fmt"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// An assessment is scoped to the independent oracle. An empty population
// is not evidence of a pass. A remark never changes the verdict.
// +link=component://docs/verifier/levels.md
type assessment struct {
	Verdict      string       `json:"verdict"`
	Declarations measurement  `json:"declarations"`
	Pairs        *measurement `json:"crossDocumentPairs,omitempty"`
	Sites        *measurement `json:"useSites,omitempty"`
	WrongExact   int          `json:"wrongExact"`
	OtherTargets int          `json:"otherTargets"`
}

func assess(level cg.AnalysisLevel, e evaluation) assessment {
	a := assessment{Verdict: "pass"}
	for k, m := range e.Measurements {
		if strings.HasPrefix(k, "declarations/contract/") {
			a.Declarations.Expected += m.Expected
			a.Declarations.Found += m.Found
		}
	}
	if level == cg.O2 {
		a.Sites = &measurement{}
	}
	if level != cg.O0 {
		a.Pairs = &measurement{}
		if m := e.Measurements["symbol_pairs/cross_document/"+string(cg.Constrained)]; m != nil {
			*a.Pairs = *m
		}
		for _, b := range e.Bindings {
			for confidence, tier := range b.ByConfidence {
				if confidence == cg.Exact {
					a.WrongExact += tier.Other
				} else {
					a.OtherTargets += tier.Other
				}
			}
			if a.Sites != nil {
				a.Sites.Expected += b.Expected
				a.Sites.Found += b.Hit
			}
		}
	}
	for _, m := range []*measurement{&a.Declarations, a.Pairs, a.Sites} {
		if m == nil {
			continue
		}
		if m.Expected == 0 {
			a.Verdict = "not_evaluated"
		}
		if m.Found < m.Expected {
			a.Verdict = "fail"
			return a
		}
	}
	if a.WrongExact > 0 {
		a.Verdict = "fail"
	} else if a.OtherTargets > 0 && a.Verdict == "pass" {
		a.Verdict = "review"
	}
	return a
}

func renderAssessments(b *strings.Builder, levels map[cg.AnalysisLevel]assessment) {
	if len(levels) == 0 {
		return
	}
	b.WriteString("\n| Level | Oracle checks | Declarations | Cross-file pairs ≥ constrained | Binding sites | Wrong exact | Other targets |\n|---|---|---:|---:|---:|---:|---:|\n")
	ratio := func(m *measurement) string {
		if m == nil {
			return "—"
		}
		return fmt.Sprintf("%d / %d", m.Found, m.Expected)
	}
	for _, level := range []cg.AnalysisLevel{cg.O0, cg.O1, cg.O2} {
		if a, ok := levels[level]; ok {
			fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %d | %d |\n", level, a.Verdict, ratio(&a.Declarations), ratio(a.Pairs), ratio(a.Sites), a.WrongExact, a.OtherTargets)
		}
	}
	b.WriteString("\nOnly independently assessed targets are scored. Operation roles use source fixtures.\n")
}

func TestLevelAssessment(t *testing.T) {
	e := evaluation{Measurements: map[string]*measurement{"declarations/contract/function": {Expected: 2, Found: 2}, "symbol_pairs/cross_document/constrained": {Expected: 1, Found: 1}}, Bindings: map[cg.RelationKind]*bindings{cg.Calls: {Expected: 2, Hit: 1}}, Remarks: map[string]int{"missed": 99}}
	check := func(level cg.AnalysisLevel, want string) {
		t.Helper()
		if got := assess(level, e); got.Verdict != want {
			t.Fatalf("%s got %+v, want %s", level, got, want)
		}
	}
	check(cg.O0, "pass")
	check(cg.O1, "pass")
	check(cg.O2, "fail")
	e.Bindings[cg.Calls].Hit++
	check(cg.O2, "pass")
	e.Bindings[cg.Calls].tier(cg.Constrained).Other++
	check(cg.O1, "review")
	e.Bindings[cg.Calls].tier(cg.Exact).Other++
	check(cg.O1, "fail")
	e.Bindings = nil
	e.Measurements["symbol_pairs/cross_document/constrained"].Found = 0
	check(cg.O1, "fail")
	e.Measurements["symbol_pairs/cross_document/constrained"].Expected = 0
	check(cg.O1, "not_evaluated")
	e.Measurements["declarations/contract/function"].Found = 1
	check(cg.O0, "fail")
}
