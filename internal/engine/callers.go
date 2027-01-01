package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/compiler/pipeline"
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

type scanRead struct {
	doc Document
	err error
}

type callerSearch struct {
	paths     []string
	scope     *searchScope
	language  string
	manifests int
	indexed   int
	scan      *scheduler.CallerScan
	revisit   []string
	preview   map[string]scanRead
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
	if c := e.callers; c != nil {
		if read, ok := c.preview[name]; ok {
			return read.doc, read.err
		}
	}
	scan := e.batch.sources.Scan
	if scan == nil {
		return e.session.readDocument(ctx, name, remaining)
	}
	if f := scan.Facts(name); f != nil {
		return Document{Path: name, Content: f.Source, Gitlink: f.Gitlink, Symlink: f.Symlink}, nil
	}
	if scan.Has(name) {
		return e.session.readDocument(ctx, name, remaining)
	}
	opts := e.batch.opts
	if scan.Len() >= opts.MaxDocuments {
		return Document{}, fmt.Errorf("%w: caller search reached document limit %d at %s", ErrBuildBudget, opts.MaxDocuments, name)
	}
	doc, err := e.session.readDocument(ctx, name, opts.MaxSourceBytes-scan.SourceBytes())
	if err != nil {
		return Document{}, err
	}
	scan.Record(name, doc.size())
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
	}
	root := e.subject.Path
	owner := b.resolution.Owner(root).Root
	search, err := c.index.Search(ctx, root, e.callerDemand, func(candidate frontend.ReferenceCandidate) {
		if candidate.ValueUse && pipeline.RequireCallback(b.sources, e.callerDemand, candidate.Path) {
			if _, admitted := b.sources.Files[candidate.Path]; admitted {
				c.revisit = append(c.revisit, candidate.Path)
			}
		}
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
	c.scan, err = scheduler.NewCallerScan(ctx, c.paths[c.manifests:], entries, root, e.callerDemand.Name, b.resolution.Imports)
	return err
}

// +spec=After the first new candidate, fill spare slots from buffered
// sources or follow a prioritized importer of a call-free module.
// Later scans fill the next batch.
// +link=component://docs/scheduler.md#反向查找调用者
func (e *evaluator) indexCallers(ctx context.Context) error {
	c := e.callers
	first := c.search == nil
	target := e.schedule.Len() + 1
	if first {
		if err := e.startSearch(ctx); err != nil {
			return err
		}
	}
	end := c.indexed
	scan := e.batch.sources.Scan
	if !first {
		end += e.schedule.CallerScanSize(e.batches.size, e.batch.opts.MaxDocuments-scan.Len())
	}
	for c.indexed < len(c.paths) {
		if first && e.schedule.Len() >= target {
			break
		}
		if !first && c.indexed >= end && e.schedule.Len() > 0 {
			break
		}
		if scan.Len() >= e.batch.opts.MaxDocuments && e.schedule.Len() > 0 && !scan.Has(c.scan.Next()) {
			break
		}
		if len(c.preview) == 0 {
			if err := e.searchSources(ctx); err != nil {
				return err
			}
		}
		f, err := e.indexNextSource(ctx)
		if err != nil {
			return err
		}
		// A forwarding module alone cannot publish a call. Give one
		// prioritized importer a spare slot. A stale hint must not restart
		// the fallback scan before the queued candidate is published.
		if first && e.schedule.Len() == target && target < e.batches.size && len(f.Calls) == 0 &&
			c.scan.HasPriority() && scan.Len() < e.batch.opts.MaxDocuments {
			if _, err := e.indexNextSource(ctx); err != nil {
				return err
			}
		}
	}
	// A buffered importer can complete a reverse path through the hit.
	// Fill spare slots without reading ahead or crossing a deferred error.
	for first && len(c.preview) > 0 && e.schedule.Len() < e.batches.size && !c.scan.HasPriority() {
		if r, ok := c.preview[c.scan.Next()]; !ok || r.err != nil {
			break
		}
		if _, err := e.indexNextSource(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Late re-exports can reveal a value use after its importer was admitted.
	if len(c.revisit) > 0 {
		slices.Sort(c.revisit)
		if err := e.discoverImports(ctx, c.revisit); err != nil {
			return err
		}
		c.revisit = nil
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

// Keep only the current search window. Stage and indexing share these
// immutable bytes and the same per-request source budget.
func (e *evaluator) searchSources(ctx context.Context) error {
	c := e.callers
	scan := e.batch.sources.Scan
	return c.scan.Search(ctx, func(name string) ([]byte, error) {
		if scan.Has(name) || scan.Len() >= e.batch.opts.MaxDocuments {
			return nil, nil
		}
		doc, err := e.readDocument(ctx, name, e.batch.opts.MaxSourceBytes)
		if c.preview == nil {
			c.preview = make(map[string]scanRead)
		}
		// Preserve a later read failure in order. Earlier inputs may still
		// publish an alias before the failing document becomes current.
		c.preview[name] = scanRead{doc: doc, err: err}
		if err != nil {
			return nil, ctx.Err()
		}
		return doc.Content, nil
	})
}

func (e *evaluator) indexNextSource(ctx context.Context) (ir.Facts, error) {
	c := e.callers
	name := c.scan.Next()
	f, err := e.indexDocument(ctx, name)
	if err != nil {
		return ir.Facts{}, err
	}
	delete(c.preview, name)
	c.scan.Commit()
	c.indexed++
	return f, nil
}

// Only selected documents enter the session cache. Scan-only facts can
// still serve a later importer within this request.
// +link=component://docs/resource.md#文档顺序与资源开销
func (e *evaluator) indexDocument(ctx context.Context, name string) (ir.Facts, error) {
	if err := ctx.Err(); err != nil {
		return ir.Facts{}, err
	}
	b, c := e.batch, e.callers
	f, staged := b.sources.Files[name]
	extracted := false
	if failure, failed := b.failures[name]; failed {
		if failure.Code == "parse_error" {
			c.search.Require(name)
			return ir.Facts{Path: name}, nil
		}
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
				if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, ErrBuildBudget) {
					return ir.Facts{}, fmt.Errorf("extract caller candidate %q: %w", name, err)
				}
				// Let normal batch admission publish the document and its parse
				// diagnostic. Never cache an empty set of facts for a failed parse.
				c.search.Require(name)
				return ir.Facts{Path: name}, nil
			}
			extracted = true
		} else {
			f = documentFacts(doc)
		}
	}
	if err := c.search.Add(ctx, c.resolver, f); err != nil {
		return ir.Facts{}, err
	}
	if extracted {
		if e.schedule.Selected(name) {
			f = b.opts.ExtractionCache.intern(e.session.seen[name], f)
		} else {
			b.sources.Scan.Retain(f)
		}
	}
	return f, nil
}
