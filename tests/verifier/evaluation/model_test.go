package evaluation_test

import (
	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

type measurement struct {
	Expected   int `json:"expected"`
	Found      int `json:"found"`
	Unexpected int `json:"unexpected"`
}

type bindings struct {
	Expected           int                             `json:"expected"`
	Hit                int                             `json:"hit"`
	ByConfidence       map[cg.Confidence]*tierBindings `json:"byConfidence"`
	MaxTargets         int                             `json:"maxTargets"`
	SilentMissing      int                             `json:"silentMissing"`
	LocalizedMissing   int                             `json:"localizedMissing"`
	DocumentGapMissing int                             `json:"documentGapMissing"`
}

type finding struct {
	Boundary   string        `json:"boundary,omitempty"`
	Category   string        `json:"category"`
	Site       oracle.Site   `json:"site"`
	Expected   string        `json:"expected,omitempty"`
	Actual     string        `json:"actual,omitempty"`
	Confidence cg.Confidence `json:"confidence,omitempty"`
	Evidence   []cg.Evidence `json:"evidence,omitempty"`
}

type evaluation struct {
	Remarks              map[string]int                `json:"remarks"`
	DiagnosticCategories map[cg.DiagnosticCategory]int `json:"diagnosticCategories,omitempty"`
	DiagnosticGroups     map[string]int                `json:"diagnosticGroups,omitempty"`
	Resolutions          []cg.ResolutionCount          `json:"resolutions,omitempty"`
	Measurements         map[string]*measurement       `json:"measurements"`
	Bindings             map[cg.RelationKind]*bindings `json:"bindings"`
	Unassessed           map[string]int                `json:"unassessed"`
	Diagnostics          map[string]int                `json:"diagnostics"`
	Findings             []finding                     `json:"findings"`
	Verdict              string                        `json:"verdict"`
}

func location(l cg.Location) oracle.Site {
	return oracle.Site{Path: l.Path, Start: l.StartByte, End: l.EndByte}
}

func (e *evaluation) metric(name string) *measurement {
	if e.Measurements[name] == nil {
		e.Measurements[name] = &measurement{}
	}
	return e.Measurements[name]
}

// Legacy candidates remain ungraded during explicit artifact re-evaluation.
// They are never emitted by the current CodeGraph API.
const legacyCandidate cg.Confidence = "candidate"

type tierBindings struct {
	Hit        int `json:"hit"`
	Other      int `json:"other"`
	Unassessed int `json:"unassessed"`
}

func (b *bindings) tier(c cg.Confidence) *tierBindings {
	if b.ByConfidence == nil {
		b.ByConfidence = map[cg.Confidence]*tierBindings{}
	}
	if b.ByConfidence[c] == nil {
		b.ByConfidence[c] = &tierBindings{}
	}
	return b.ByConfidence[c]
}
func (b *bindings) otherTargets() int {
	n := 0
	for _, v := range b.ByConfidence {
		n += v.Other
	}
	return n
}
