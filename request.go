package codegraph

import (
	"context"
	"errors"
	"fmt"

	"github.com/compforge/codegraph/internal/scheduler"
)

// AnalysisStatus describes coverage of a request, independently of diagnostics.
type AnalysisStatus string

const (
	AnalysisComplete AnalysisStatus = "complete"
	AnalysisPartial  AnalysisStatus = "partial"
	AnalysisFailed   AnalysisStatus = "failed"
)

// SessionReport pairs one publication with the remaining work in this request.
// Pending includes the uncommitted batch and known queued paths. With
// forward discovery, unread documents may reveal additional dependencies.
type SessionReport struct {
	AnalysisReport
	Status  AnalysisStatus `json:"status"`
	Pending []string       `json:"pending,omitempty"`
	// Unindexed lists paths whose reverse reference coverage is still unknown.
	Unindexed []string `json:"unindexed,omitempty"`
	// SubjectID identifies the requested callable in this publication.
	SubjectID string `json:"subjectID,omitempty"`
}

// AnalysisGoal selects the evidence needed for a particular query.
type AnalysisGoal struct {
	incoming bool
	path     string
	offset   int
}

// CalleesAt selects the callable whose declaration name contains the
// zero-based byte offset. Its document is the first root.
func CalleesAt(path string, offset int) *AnalysisGoal {
	return &AnalysisGoal{path: path, offset: offset}
}

// CallersAt selects incoming calls to the declaration whose name contains
// the zero-based byte offset. SearchScope bounds the caller search.
func CallersAt(path string, offset int) *AnalysisGoal {
	return &AnalysisGoal{incoming: true, path: path, offset: offset}
}

// AnalysisRequest selects the starting documents and the depth of analysis.
// Level defaults to the session level. Individual roots are read in first
// occurrence order. AllDocuments uses snapshot-relative path order.
type AnalysisRequest struct {
	Scope SearchScope
	Roots []Root
	// Goal selects the discovery strategy. Roots may supply extra documents.
	Goal  *AnalysisGoal
	Level AnalysisLevel
	// FollowImports expands explicit roots through static imports and
	// language prerequisites within Scope. Automatically discovered documents
	// are ranked after explicit roots. AllDocuments is already exhaustive.
	FollowImports bool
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

// +spec=Validate paths, scope and goal options before reading any material.
// Matching a declaration requires the first extraction.
// +link=component://docs/analysis.md#同一快照上的多次请求
func (s *Session) newEvaluator(ctx context.Context, req AnalysisRequest, b *Batch) (*evaluator, error) {
	if goal := req.Goal; goal != nil {
		if goal.path == "" || goal.offset < 0 {
			return nil, errors.New("call query requires a document path and nonnegative byte offset")
		}
		if b.opts.Level == O0 {
			return nil, errors.New("call query requires O1 or O2")
		}
		if req.FollowImports {
			return nil, errors.New("call query already selects imports, omit FollowImports")
		}
		req.Roots = append([]Root{DocumentRoot(goal.path)}, req.Roots...)
	}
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
	documents := make(snapshotPaths, len(req.Scope.Documents))
	for _, name := range req.Scope.Documents {
		if s.catalog[name] != DocumentNodeKind {
			return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, name)
		}
		documents[name] = DocumentNodeKind
	}
	allowed := func(name string) bool {
		return s.catalog[name] == DocumentNodeKind && s.config.allowed(name) &&
			(len(documents) == 0 || documents[name] == DocumentNodeKind) &&
			(len(components) == 0 || components[s.config.resolution.Owner(name).Root])
	}
	e := &evaluator{session: s, batch: b, goal: req.Goal}
	var paths []string
	if len(req.Roots) == 1 && req.Roots[0].all {
		candidates := s.catalog
		if len(documents) > 0 {
			candidates = documents
		}
		for name := range candidates {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if allowed(name) {
				paths = append(paths, name)
			}
		}
		e.queue = scheduler.All(paths)
		return e, nil
	}

	paths = make([]string, 0, len(req.Roots))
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
		if !allowed(name) {
			return nil, fmt.Errorf("root %q is outside search scope", name)
		}
		paths = append(paths, name)
	}
	e.queue = scheduler.New(paths, allowed)
	if req.Goal != nil && req.Goal.incoming {
		search, err := s.callerSearch(ctx, req.Goal.path, allowed)
		if err != nil {
			return nil, err
		}
		e.callers = search
	}
	if req.FollowImports || req.Goal != nil {
		e.dependencies = s.dependencies(b.documents, allowed)
	}
	return e, nil
}
