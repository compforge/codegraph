package engine

import (
	"context"
	"fmt"
	"path"

	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/scheduler"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// searchScope binds a request to the session's catalog. Exact document
// selections also bound enumeration for exhaustive and reverse searches.
type searchScope struct {
	session                 *Session
	candidates              snapshotPaths
	components, directories map[string]bool
}

func (s *Session) searchScope(ctx context.Context, scope analysis.Scope) (*searchScope, error) {
	visible := &searchScope{session: s, candidates: s.catalog}
	if len(scope.Components) > 0 {
		visible.components = make(map[string]bool, len(scope.Components))
		for _, root := range scope.Components {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if _, ok := s.config.resolution.Components[root]; !ok {
				return nil, fmt.Errorf("unknown component %q", root)
			}
			visible.components[root] = true
		}
	}
	if len(scope.Directories) > 0 {
		visible.directories = make(map[string]bool, len(scope.Directories))
		for _, dir := range scope.Directories {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if dir != "." && s.catalog[dir] != pkg.DirectoryNodeKind {
				return nil, fmt.Errorf("unknown directory %q", dir)
			}
			visible.directories[dir] = true
		}
	}
	if len(scope.Documents) > 0 {
		visible.candidates = make(snapshotPaths, len(scope.Documents))
		for _, name := range scope.Documents {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if s.catalog[name] != pkg.DocumentNodeKind {
				return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, name)
			}
			visible.candidates[name] = pkg.DocumentNodeKind
		}
	}
	return visible, nil
}

// +spec=Roots, forward imports, caller scans and exhaustive coverage all obey the same visibility rules.
// +link=component://docs/analysis.md#同一快照上的多次请求
func (v *searchScope) allows(name string) bool {
	if v.candidates[name] != pkg.DocumentNodeKind || !v.session.config.allowed(name) {
		return false
	}
	if len(v.components) > 0 && !v.components[v.session.config.resolution.Owner(name).Root] {
		return false
	}
	if len(v.directories) == 0 {
		return true
	}
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		if v.directories[dir] {
			return true
		}
		if dir == "." {
			return false
		}
	}
}

// +spec=Expand component roots in place before reading any source. Missing
// entry metadata cannot trigger a scan or silently narrow requested coverage.
// +link=component://docs/analysis.md#组件入口
func (v *searchScope) rootPaths(ctx context.Context, roots []analysis.Root) ([]string, error) {
	var paths []string
	expanded := make(map[string]bool)
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !root.IsComponent() {
			paths = append(paths, root.Path())
			continue
		}
		dir := root.Path()
		if expanded[dir] {
			continue
		}
		c, ok := v.session.config.resolution.Components[dir]
		if !ok {
			return nil, fmt.Errorf("unknown component %q", dir)
		}
		if len(c.Entrypoints) == 0 {
			return nil, fmt.Errorf("component %q has no declared entrypoints", dir)
		}
		paths = append(paths, c.Entrypoints...)
		expanded[dir] = true
	}
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if v.session.catalog[name] != pkg.DocumentNodeKind {
			return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, name)
		}
		if !v.allows(name) {
			return nil, fmt.Errorf("root %q is outside search scope", name)
		}
	}
	return paths, nil
}

func (s *Session) newEvaluator(ctx context.Context, req analysis.Request, b *Batch) (*evaluator, error) {
	scope, err := s.searchScope(ctx, req.Scope)
	if err != nil {
		return nil, err
	}
	roots, err := scope.rootPaths(ctx, req.Roots)
	if err != nil {
		return nil, err
	}
	input := scheduler.Input{Goal: req.Goal, Roots: roots, Allowed: scope.allows}
	if req.Goal == analysis.All {
		for name := range scope.candidates {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if scope.allows(name) {
				input.Documents = append(input.Documents, name)
			}
		}
	}
	e := &evaluator{session: s, batch: b, schedule: scheduler.New(input)}
	e.batches = newBatchPlan(req.Goal, e.schedule.Len(), req.InitialBatchSize, b.opts.MaxDocuments)
	if e.batches.multiple(e.schedule.Len()) && b.opts.Level != analysis.O0 {
		e.incremental = ir.NewIncrementalState(scope.allows)
	}
	if len(req.Roots) > 0 && req.Roots[0].IsSymbol() {
		e.root = req.Roots[0]
	}
	if e.schedule.PrioritizeCallees() {
		adapter := frontend.Lookup(frontend.Detect(e.root.Path()))
		e.calleeDemand = pipeline.NewCalleeDemand(roots, adapter.PackageImports)
		for _, path := range roots[1:] {
			b.sources.Require(path, ir.Demand{Kind: ir.DependencyClosure})
		}
	}
	if e.schedule.NeedsIndex() {
		search, err := scope.callerSearch(ctx, e.root.Path())
		if err != nil {
			return nil, err
		}
		e.callers = search
		if !search.cached {
			cache := b.opts.ExtractionCache
			b.sources.Scan = ir.NewDocumentScan(min(defaultCacheDocuments, cache.maxDocuments), min(defaultCacheSourceBytes, cache.maxSourceBytes))
		}
	}
	if e.schedule.DiscoverImports() {
		e.dependencies = scope.dependencies(&b.sources.Scope)
	}
	return e, nil
}
