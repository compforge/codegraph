package analysis

import "github.com/compforge/codegraph/pkg"

// Status describes coverage of a request, independently of diagnostics.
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
	pkg.AnalysisReport
	Status  Status   `json:"status"`
	Pending []string `json:"pending,omitempty"`
	// Unindexed lists paths whose reverse reference coverage is still unknown.
	Unindexed []string `json:"unindexed,omitempty"`
	// SubjectID identifies the requested callable in this publication.
	SubjectID string `json:"subjectID,omitempty"`
}
