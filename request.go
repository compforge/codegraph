package codegraph

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// AnalysisStatus describes coverage of a request, independently of diagnostics.
type AnalysisStatus string

const (
	AnalysisComplete AnalysisStatus = "complete"
	AnalysisPartial  AnalysisStatus = "partial"
	AnalysisFailed   AnalysisStatus = "failed"
)

// SessionReport pairs one publication with the remaining work in this request.
// Pending includes the whole uncommitted batch. It is unknown for invalid requests.
type SessionReport struct {
	AnalysisReport
	Status  AnalysisStatus `json:"status"`
	Pending []string       `json:"pending,omitempty"`
}

// AnalysisRequest selects the starting documents and the depth of analysis.
// Level defaults to the session level. Individual roots are read in first
// occurrence order. AllDocuments uses snapshot-relative path order.
type AnalysisRequest struct {
	Scope SearchScope
	Roots []Root
	Level AnalysisLevel
	// InitialBatchSize defaults to one. Later batches double in size.
	InitialBatchSize int
	// OnPublish runs synchronously before the next read. It may retain the
	// graph and report but must not call Analyze or Release on this session.
	OnPublish func(*Graph, SessionReport)
}

// SearchScope restricts the snapshot by component root and exact document path.
// Within a field entries are alternatives. Both restrictions apply when set.
// A document belongs to its deepest enclosing component.
type SearchScope struct {
	Components []string
	Documents  []string
}

// Root identifies an analysis starting point. Use DocumentRoot or AllDocuments.
type Root struct {
	path string
	all  bool
}

// DocumentRoot selects exactly one snapshot-relative path.
func DocumentRoot(path string) Root { return Root{path: path} }

// AllDocuments selects every document within the request's search scope.
func AllDocuments() []Root { return []Root{{all: true}} }

// +spec=Validate the entire request against the snapshot before reading any material.
// +link=component://docs/analysis.md#同一快照上的多次请求
func (s *Session) selectDocuments(ctx context.Context, req AnalysisRequest) ([]string, error) {
	if len(req.Roots) == 0 {
		return nil, errors.New("analysis requires roots")
	}
	components := make(map[string]bool, len(req.Scope.Components))
	for _, root := range req.Scope.Components {
		if _, ok := s.config.resolution.Components[root]; !ok {
			return nil, fmt.Errorf("unknown component %q", root)
		}
		components[root] = true
	}
	allowed := func(name string) bool {
		return s.config.allowed(name) && (len(components) == 0 || components[s.config.resolution.Owner(name).Root])
	}
	documents := make(snapshotPaths, len(req.Scope.Documents))
	for _, name := range req.Scope.Documents {
		if s.catalog[name] != DocumentNodeKind {
			return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, name)
		}
		documents[name] = DocumentNodeKind
	}
	var ordered []string
	if len(req.Roots) == 1 && req.Roots[0].all {
		candidates := s.catalog
		if len(documents) > 0 {
			candidates = documents
		}
		for name, kind := range candidates {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if kind == DocumentNodeKind && allowed(name) {
				ordered = append(ordered, name)
			}
		}
		slices.Sort(ordered)
		return ordered, nil
	}

	seen := make(map[string]bool)
	for _, root := range req.Roots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if root.all {
			return nil, errors.New("AllDocuments cannot be combined with individual roots")
		}
		name := root.path
		if s.catalog[name] != DocumentNodeKind {
			return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, name)
		}
		if !allowed(name) || len(documents) > 0 && documents[name] != DocumentNodeKind {
			return nil, fmt.Errorf("root %q is outside search scope", name)
		}
		if !seen[name] {
			ordered = append(ordered, name)
			seen[name] = true
		}
	}
	return ordered, nil
}
