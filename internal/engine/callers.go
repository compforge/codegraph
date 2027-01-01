package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/scheduler"
)

// A session keeps one completed index. Resolution depends on the exact
// visible set, including manifests and module shadowing.
type callerIndex struct {
	paths []string
	refs  *frontend.ReferenceIndex
}

type callerSearch struct {
	paths     []string
	scope     *searchScope
	language  string
	manifests int
	indexed   int
	scan      *scheduler.CallerScan
	cached    bool
	index     *frontend.ReferenceIndex
	search    *frontend.ReferenceSearch
	resolver  *frontend.Dependencies
	extractor *Extractor
}

func (v *searchScope) callerSearch(ctx context.Context, root string) (*callerSearch, error) {
	s := v.session
	search := &callerSearch{scope: v, language: frontend.Detect(root)}
	var paths []string
	for name := range v.candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !v.allows(name) || !frontend.ReferenceInput(search.language, name) {
			continue
		}
		// Keep manifests at the front without copying the full source list.
		paths = append(paths, name)
		if frontend.IsManifest(name) {
			last := len(paths) - 1
			paths[search.manifests], paths[last] = name, paths[search.manifests]
			search.manifests++
		}
	}
	// Keep the index key canonical across subjects and entry preferences.
	slices.Sort(paths[:search.manifests])
	slices.Sort(paths[search.manifests:])
	search.paths = paths
	search.cached = s.references != nil && slices.Equal(paths, s.references.paths)
	if search.cached {
		search.indexed = len(paths)
	}
	return search, nil
}

func (c *callerSearch) unindexed() []string {
	if c.scan != nil {
		return c.scan.Pending()
	}
	return slices.Clone(c.paths[c.indexed:])
}

// The component order breaks ties for paths without import evidence.
// +link=component://docs/scheduler.md#反向查找调用者
func (v *searchScope) scanEntrypoints(ctx context.Context) ([]string, error) {
	components := v.session.config.resolution.Components
	var dirs []string
	for root, c := range components {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(c.Entrypoints) > 0 && (len(v.components) == 0 || v.components[root]) {
			dirs = append(dirs, root)
		}
	}
	slices.Sort(dirs)
	var paths []string
	for _, dir := range dirs {
		for _, name := range components[dir].Entrypoints {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if v.allows(name) {
				paths = append(paths, name)
			}
		}
	}
	return paths, nil
}

// A cold lookup reads some paths for indexing only, others again to
// compile them, and may have extra roots outside the indexed language.
// Charge the union once, including any explicit roots staged after the scan.
func (e *evaluator) readDocument(ctx context.Context, name string, remaining int64) (Document, error) {
	if e.scanned == nil || e.scanned[name] {
		return e.session.readDocument(ctx, name, remaining)
	}
	opts := e.batch.opts
	if len(e.scanned) >= opts.MaxDocuments {
		return Document{}, fmt.Errorf("%w: caller search reached document limit %d at %s", ErrBuildBudget, opts.MaxDocuments, name)
	}
	doc, err := e.session.readDocument(ctx, name, opts.MaxSourceBytes-e.scanBytes)
	if err != nil {
		return Document{}, err
	}
	e.scanned[name] = true
	e.scanBytes += doc.size()
	return doc, nil
}

// A search borrows its index for one request. Only completed indexes enter
// the session, so cancellation never changes coverage for later requests.
func (e *evaluator) startSearch(ctx context.Context) error {
	c, b := e.callers, e.batch
	if c.cached {
		c.index = e.session.references.refs
	} else {
		c.index = frontend.NewReferenceIndex(c.language)
		var err error
		c.extractor, err = b.newExtractor()
		if err != nil {
			return err
		}
		e.scanned = make(map[string]bool)
		for name := range b.sources.Files {
			e.scanned[name] = true
		}
		for name := range b.failures {
			e.scanned[name] = true
		}
		e.scanBytes = b.sourceBytes
	}
	root := e.subject.Path
	owner := b.resolution.Owner(root).Root
	target := b.sources.Nodes[e.subject]
	search, err := c.index.Search(ctx, root, target.Name, func(candidate frontend.ReferenceCandidate) {
		if c.scan != nil && candidate.ReverseDepth != 0 {
			c.scan.Follow(candidate.Path)
		}
		e.schedule.Propose(scheduler.Proposal{
			Path: candidate.Path, Manifest: frontend.IsManifest(candidate.Path),
			ReverseDepth: candidate.ReverseDepth, CallMatch: candidate.CallMatch,
			Local: owner != "" && owner == b.resolution.Owner(candidate.Path).Root,
		})
	})
	if err != nil {
		return err
	}
	c.search = search
	if c.cached {
		return nil
	}

	// Resolve all configuration before interpreting a single import.
	manifests := make(map[string]ir.Facts, c.manifests)
	for _, name := range c.paths[:c.manifests] {
		f, err := e.indexDocument(ctx, name)
		if err != nil {
			return err
		}
		manifests[name] = f
		c.indexed++
	}
	// Scan-only manifests can propose callers but cannot affect the
	// binding environment of the admitted graph.
	scope := ir.NewAnalysisScope(manifests)
	scope.Resolution = b.resolution.WithGoModule(b.opts.ModulePath)
	scanGraph := ir.NewSources(scope)
	c.resolver = c.scope.dependencies(&scanGraph.Scope)
	c.resolver.Revisit(c.paths[:c.manifests])
	entries, err := c.scope.scanEntrypoints(ctx)
	if err != nil {
		return err
	}
	sources := c.paths[c.manifests:]
	if len(entries) > 0 {
		sources = slices.Clone(sources)
		scheduler.OrderDocuments(sources, entries)
	}
	c.scan, err = scheduler.NewCallerScan(ctx, sources, root, target.Name, b.resolution.Imports)
	return err
}

// +spec=Yield on the first new candidate. A call-free module can share
// its batch with a prioritized importer. Later scans fill the next batch.
// +link=component://docs/scheduler.md#反向查找调用者
func (e *evaluator) indexCallers(ctx context.Context) error {
	c := e.callers
	target := max(1, e.batches.size)
	if c.search == nil {
		target = e.schedule.Len() + 1
		if err := e.startSearch(ctx); err != nil {
			return err
		}
	} else if e.schedule.Len() >= target {
		return nil
	}
	for c.indexed < len(c.paths) && e.schedule.Len() < target {
		f, err := e.indexNextSource(ctx)
		if err != nil {
			return err
		}
		// A forwarding module alone cannot publish a call. Give one
		// prioritized importer a spare slot. A stale hint must not restart
		// the fallback scan before the queued candidate is published.
		if e.schedule.Len() == target && target < e.batches.size && len(f.Calls) == 0 &&
			c.scan.HasPriority() && len(e.scanned) < e.batch.opts.MaxDocuments {
			if _, err := e.indexNextSource(ctx); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.schedule.Scanned()
	if c.indexed == len(c.paths) {
		if !c.cached {
			e.session.references = &callerIndex{paths: c.paths, refs: c.index}
		}
		e.callers = nil
	}
	return nil
}

func (e *evaluator) indexNextSource(ctx context.Context) (ir.Facts, error) {
	c := e.callers
	f, err := e.indexDocument(ctx, c.scan.Next())
	if err != nil {
		return ir.Facts{}, err
	}
	c.scan.Commit()
	c.indexed++
	return f, nil
}

// Admit only selected facts to the extraction cache. An importer discovered
// later through a forwarding module can be re-read with snapshot validation.
// +link=component://docs/resource.md#文档顺序与资源开销
func (e *evaluator) indexDocument(ctx context.Context, name string) (ir.Facts, error) {
	if err := ctx.Err(); err != nil {
		return ir.Facts{}, err
	}
	b, c := e.batch, e.callers
	f, staged := b.sources.Files[name]
	extracted := false
	if failure, failed := b.failures[name]; failed {
		if failure.Code != "excluded_material" {
			return ir.Facts{}, fmt.Errorf("index %q: %s", name, failure.Message)
		}
		f.Path = name
	} else if !staged {
		doc, err := e.readDocument(ctx, name, b.opts.MaxSourceBytes)
		if err != nil {
			return ir.Facts{}, err
		}
		if b.parsesDocument(doc) {
			f, err = c.extractor.extract(ctx, extractionInput{document: doc, transient: true})
			if err != nil {
				return ir.Facts{}, fmt.Errorf("extract caller candidate %q: %w", name, err)
			}
			extracted = true
		} else {
			f = documentFacts(doc)
		}
	}
	if err := c.search.Add(ctx, c.resolver, f); err != nil {
		return ir.Facts{}, err
	}
	if extracted && e.schedule.Selected(name) {
		f = b.opts.ExtractionCache.intern(e.session.seen[name], f)
	}
	return f, nil
}
