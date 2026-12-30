package engine

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/scheduler"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +spec=Validate paths and scope before reading any material.
// Matching a declaration requires the first extraction.
// +link=component://docs/analysis.md#同一快照上的多次请求
func (s *Session) newEvaluator(ctx context.Context, req analysis.Request, b *Batch) (*evaluator, error) {
	if goal := req.Goal; goal.Path() != "" {
		req.Roots = append([]analysis.Root{analysis.DocumentRoot(goal.Path())}, req.Roots...)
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
		if s.catalog[name] != pkg.DocumentNodeKind {
			return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, name)
		}
		documents[name] = pkg.DocumentNodeKind
	}
	allowed := func(name string) bool {
		return s.catalog[name] == pkg.DocumentNodeKind && s.config.allowed(name) &&
			(len(documents) == 0 || documents[name] == pkg.DocumentNodeKind) &&
			(len(components) == 0 || components[s.config.resolution.Owner(name).Root])
	}
	e := &evaluator{session: s, batch: b}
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
	} else {
		paths = make([]string, 0, len(req.Roots))
		for _, root := range req.Roots {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := root.Path()
			if s.catalog[name] != pkg.DocumentNodeKind {
				return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, name)
			}
			if !allowed(name) {
				return nil, fmt.Errorf("root %q is outside search scope", name)
			}
			paths = append(paths, name)
		}
	}
	e.schedule = scheduler.New(req, paths, allowed, b.opts.MaxDocuments)
	if e.schedule.NeedsIndex() {
		search, err := s.callerSearch(ctx, req.Goal.Path(), allowed)
		if err != nil {
			return nil, err
		}
		e.callers = search
	}
	if e.schedule.DiscoverImports() {
		e.dependencies = s.dependencies(b.documents, allowed)
	}
	return e, nil
}
