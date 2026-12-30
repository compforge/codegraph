package codegraph

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/backend/graph"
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
	allowed   func(string) bool
	language  string
	manifests int
	next      int
	cached    bool
	index     *frontend.ReferenceIndex
	search    *frontend.ReferenceSearch
	resolver  *frontend.Dependencies
	extractor *Extractor
}

func (s *Session) callerSearch(ctx context.Context, root string, allowed func(string) bool) (*callerSearch, error) {
	search := &callerSearch{allowed: allowed, language: frontend.Detect(root)}
	var sources []string
	for name := range s.catalog {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !allowed(name) || !frontend.ReferenceInput(search.language, name) {
			continue
		}
		if frontend.IsManifest(name) {
			search.paths = append(search.paths, name)
		} else {
			sources = append(sources, name)
		}
	}
	slices.Sort(search.paths)
	slices.Sort(sources)
	search.manifests = len(search.paths)
	search.paths = append(search.paths, sources...)
	search.cached = s.references != nil && slices.Equal(search.paths, s.references.paths)
	if search.cached {
		search.next = len(search.paths)
	}
	return search, nil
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
		for name := range b.documents {
			e.scanned[name] = true
		}
		for name := range b.failures {
			e.scanned[name] = true
		}
		e.scanBytes = b.sourceBytes
	}
	goal := e.schedule.Goal()
	owner := b.resolution.Owner(goal.Path()).Root
	target, _ := e.published.Node(e.subjectID)
	search, err := c.index.Search(ctx, goal.Path(), target.Name, func(name string, dependent bool) {
		e.schedule.Propose(scheduler.Proposal{
			Path: name, Manifest: frontend.IsManifest(name), Dependent: dependent,
			Local: owner != "" && owner == b.resolution.Owner(name).Root,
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
	c.resolver = e.session.dependencies(manifests, c.allowed)
	for _, name := range c.paths[:c.manifests] {
		f, err := e.indexDocument(ctx, name)
		if err != nil {
			return err
		}
		manifests[name] = f
		c.next++
	}
	c.resolver.Configure(manifests, c.paths[:c.manifests])
	return nil
}

// +spec=Yield to compilation as soon as the scheduler requests a batch.
// Forward discovery can still fill the batch with dependencies.
// +link=component://docs/engine.md#反向查找调用者
func (e *evaluator) indexCallers(ctx context.Context) error {
	c := e.callers
	if c.search == nil {
		if err := e.startSearch(ctx); err != nil {
			return err
		}
	}
	for c.next < len(c.paths) && e.schedule.Next() == scheduler.Scan {
		if _, err := e.indexDocument(ctx, c.paths[c.next]); err != nil {
			return err
		}
		c.next++
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	complete := c.next == len(c.paths)
	e.schedule.Scanned(complete, graph.Diagnostics(e.published))
	if complete {
		if !c.cached {
			e.session.references = &callerIndex{paths: c.paths, refs: c.index}
		}
		e.callers = nil
	}
	return nil
}

// Admit only selected facts to the extraction cache. An importer discovered
// later through a forwarding module can be re-read with snapshot validation.
// +link=component://docs/resource.md#文档顺序与资源开销
func (e *evaluator) indexDocument(ctx context.Context, name string) (ir.Facts, error) {
	if err := ctx.Err(); err != nil {
		return ir.Facts{}, err
	}
	b, c := e.batch, e.callers
	f, staged := b.documents[name]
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
		b.opts.ExtractionCache.put(e.session.seen[name], f)
	}
	return f, nil
}
