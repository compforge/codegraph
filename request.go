package codegraph

import (
	"context"
	"errors"
	"fmt"

	"github.com/compforge/codegraph/internal/scheduler"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +spec=Validate paths, scope and goal options before reading any material.
// Matching a declaration requires the first extraction.
// +link=component://docs/analysis.md#同一快照上的多次请求
func (s *Session) newEvaluator(ctx context.Context, req analysis.Request, b *Batch) (*evaluator, error) {
	if goal := req.Goal; goal != nil {
		if goal.Path() == "" || goal.Offset() < 0 {
			return nil, errors.New("call query requires a document path and nonnegative byte offset")
		}
		if b.opts.Level == O0 {
			return nil, errors.New("call query requires O1 or O2")
		}
		if req.FollowImports {
			return nil, errors.New("call query already selects imports, omit FollowImports")
		}
		req.Roots = append([]analysis.Root{analysis.DocumentRoot(goal.Path())}, req.Roots...)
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
	if len(req.Roots) == 1 && req.Roots[0].IsAll() {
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
		if root.IsAll() {
			return nil, errors.New("analysis.AllDocuments cannot be combined with individual roots")
		}
		name := root.Path()
		if s.catalog[name] != DocumentNodeKind {
			return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, name)
		}
		if !allowed(name) {
			return nil, fmt.Errorf("root %q is outside search scope", name)
		}
		paths = append(paths, name)
	}
	e.queue = scheduler.New(paths, allowed)
	if req.Goal != nil && req.Goal.Incoming() {
		search, err := s.callerSearch(ctx, req.Goal.Path(), allowed)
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
