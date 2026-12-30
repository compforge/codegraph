package graph

import (
	"iter"
	"slices"
	"testing"
)

type rule []Gap

func (r rule) Gaps(GapContext) iter.Seq[Gap] {
	if r == nil {
		return nil
	}
	return slices.Values(r)
}

// +case=Only a checked rule can establish completeness. Discovering an
// earlier unmet requirement can lower a previous result.
// +link=component://docs/ir/README.md#语义完整性
func TestEvaluateLevel(t *testing.T) {
	for _, tc := range []struct {
		through Level
		gaps    rule
		want    Level
	}{
		{O2, nil, Unknown},
		{Unknown, rule{}, Unknown},
		{O0, rule{}, O0},
		{O1, rule{}, O1},
		{O2, rule{}, O2},
		{O2, rule{{Required: O2}}, O1},
		{O2, rule{{Required: O1}, {Required: O2}}, O0},
		{O2, rule{{Required: O2}, {Required: O1}}, O0},
		{O2, rule{{Required: O0}}, Unknown},
		{O0, rule{{Required: O2}}, O0},
	} {
		if got := EvaluateLevel(tc.gaps, GapContext{Through: tc.through}); got != tc.want {
			t.Errorf("evaluate %+v = %q", tc, got)
		}
	}
}

func TestElementIdentity(t *testing.T) {
	n := Node[int]{Ref: 1}
	e := Edge[int]{Source: n.Key(), Target: 2}
	n.Level, e.Level = O2, O1
	if n.Key() != 1 || e.SourceKey() != n.Key() || e.TargetKey() != 2 {
		t.Fatal(n, e)
	}
}
