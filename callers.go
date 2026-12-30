package codegraph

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
	allowed   func(string) bool
	language  string
	manifests int
	next      int
	cached    bool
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

// +spec=Publish a reverse index only after covering the entire scoped catalog.
// An interrupted scan leaves the last graph and an explicit unindexed suffix.
// +link=component://docs/engine.md#反向查找调用者
func (e *evaluator) indexCallers(ctx context.Context) error {
	search, b := e.callers, e.batch
	q, err := newBatchQueue(b)
	if err != nil {
		return err
	}
	manifests := make(map[string]ir.Facts, search.manifests)
	resolver := e.session.dependencies(manifests, search.allowed)
	index := frontend.NewReferenceIndex(search.language)
	e.scanned = make(map[string]bool)
	for name := range b.documents {
		e.scanned[name] = true
	}
	for name := range b.failures {
		e.scanned[name] = true
	}
	e.scanBytes = b.sourceBytes
	for i, name := range search.paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, staged := b.documents[name]
		if failure, failed := b.failures[name]; failed {
			if failure.Code != "excluded_material" {
				return fmt.Errorf("index %q: %s", name, failure.Message)
			}
			f.Path = name
		} else if !staged {
			doc, err := e.readDocument(ctx, name, b.opts.MaxSourceBytes)
			if err != nil {
				return err
			}
			f, err = q.extractForAnalysis(ctx, doc)
			if err != nil {
				return fmt.Errorf("extract caller candidate %q: %w", name, err)
			}
		}
		if i < search.manifests {
			manifests[name] = f
			if i+1 == search.manifests {
				resolver.Configure(manifests, search.paths[:search.manifests])
			}
		}
		if err := resolver.IndexReferences(ctx, index, f); err != nil {
			return err
		}
		search.next++
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.session.references = &callerIndex{paths: search.paths, refs: index}
	return nil
}

func (e *evaluator) proposeCallers(ctx context.Context) error {
	index := e.session.references
	n := e.published.nodes[e.subjectID]
	owner := e.batch.resolution.Owner(e.schedule.Goal().Path()).Root
	err := index.refs.Candidates(ctx, e.schedule.Goal().Path(), n.Name, func(name string, dependent bool) {
		e.schedule.Propose(scheduler.Proposal{
			Path: name, Manifest: frontend.IsManifest(name), Dependent: dependent,
			Local: owner != "" && owner == e.batch.resolution.Owner(name).Root,
		})
	})
	if err != nil {
		return err
	}
	e.schedule.FinishScan(e.published.report.Diagnostics)
	e.callers = nil
	return nil
}
