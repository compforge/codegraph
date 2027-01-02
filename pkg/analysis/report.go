package analysis

import (
	"time"

	"github.com/compforge/codegraph/pkg"
)

// Status describes request execution, independently of diagnostics.
type Status string

const (
	Complete Status = "complete"
	Partial  Status = "partial"
	Failed   Status = "failed"
)

// Report pairs one publication with the remaining work in this request.
// Pending includes the uncommitted batch and known queued paths. With
// forward discovery, unread documents may reveal additional dependencies.
type Report struct {
	GraphReport
	Goal    Goal     `json:"goal"`
	Status  Status   `json:"status"`
	Pending []string `json:"pending,omitempty"`
	// Unindexed lists paths whose reverse reference coverage is still unknown.
	Unindexed []string `json:"unindexed,omitempty"`
	// SubjectID identifies the requested callable in this publication.
	SubjectID string `json:"subjectID,omitempty"`
}

// LocalReport separates exploratory coverage and diagnostics from the final
// publication. Added lists non-seed paths selected for the final build.
type LocalReport struct {
	GraphReport
	Exploration *GraphReport `json:"exploration,omitempty"`
	Added       []string     `json:"added,omitempty"`
	// Omitted lists eligible paths left out by MaxAdded, not unrelated candidates.
	Omitted []string `json:"omitted,omitempty"`
}

// GraphReport describes the published graph and its local information gaps.
// Analyze and Wait return execution failures separately. Diagnostics
// describe local gaps and leave unrelated graph facts usable.
// +spec=`Candidate relations and local gaps remain usable analysis results`
type GraphReport struct {
	Snapshot         string           `json:"snapshot"`
	Documents        []string         `json:"documents"`
	Diagnostics      []pkg.Diagnostic `json:"diagnostics"`
	Remarks          Remarks          `json:"remarks"`
	Nodes, Relations int
	Materials        MaterialReport    `json:"materials"`
	Analysis         CompilerReport    `json:"analysis"`
	Selection        SelectionReport   `json:"selection"`
	Publication      PublicationReport `json:"publication"`
}

// Stage reports distinguish semantic work from the public object count.
// MaterialReport counts current document outcomes; scope and policy rejections are excluded.
// +spec=Submitted equals Accepted plus Excluded plus Failed.
type MaterialReport struct{ Submitted, Accepted, Excluded, Failed int }

type CompilerReport struct {
	// OmittedMemberReads counts selectors that did not seed standalone
	// inference after name binding. They can still supply other operands.
	OmittedMemberReads int
	Resolutions        []pkg.ResolutionCount
	Level              Level

	Entities, RawUses, Uses, Relations, Evidence, TypeSteps, FlowSteps int
	Duration                                                           time.Duration
}

type SelectionReport struct {
	Core, Bridges, Context, Steps int
	Duration                      time.Duration
}

type PublicationReport struct {
	References int
	Duration   time.Duration
}

// Clone detaches all slices and optional outlines for a caller to retain.
func (r GraphReport) Clone() GraphReport {
	r.Analysis.Resolutions = append([]pkg.ResolutionCount(nil), r.Analysis.Resolutions...)
	r.Documents = append([]string(nil), r.Documents...)
	r.Diagnostics = cloneDiagnostics(r.Diagnostics)
	r.Remarks.Missed = cloneDiagnostics(r.Remarks.Missed)
	r.Remarks.Analysis = cloneDiagnostics(r.Remarks.Analysis)
	return r
}

func cloneDiagnostics(in []pkg.Diagnostic) []pkg.Diagnostic {
	out := append([]pkg.Diagnostic(nil), in...)
	for i := range out {
		if out[i].Outline != nil {
			outline := *out[i].Outline
			out[i].Outline = &outline
		}
	}
	return out
}
