package engine

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"sync"

	"github.com/alitto/pond/v2"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// batchQueue coordinates Batch document submission. Facts-only batches never
// allocate its parser, task pool, pending batches or exploration cache.
type batchQueue struct {
	*Batch

	extractor      *Extractor
	asyncMu        sync.Mutex
	asyncPool      pond.ResultPool[ir.Facts]
	building       bool
	pending        []Document
	pendingWorkers *sync.WaitGroup
	pendingWorks   []*buildWork
	latestWork     *buildWork
	documentTasks  map[string]documentTask
	factCacheMu    sync.Mutex
	factCache      map[string]factCacheEntry
}

func (b *Batch) newExtractor() (*Extractor, error) {
	return NewExtractor(ExtractionOptions{Concurrency: b.opts.Resources.Concurrency, MaxDocumentBytes: b.opts.MaxDocumentBytes, ParseTimeout: b.opts.ParseTimeout, Cache: b.opts.ExtractionCache})
}

func newBatchQueue(b *Batch) (*batchQueue, error) {
	e, err := b.newExtractor()
	if err != nil {
		return nil, err
	}
	return &batchQueue{Batch: b, extractor: e, documentTasks: map[string]documentTask{}, factCache: map[string]factCacheEntry{}}, nil
}

// documentTask retains the submitted bytes so repeated paths cannot silently
// change the source snapshot while their extraction is in flight.
type documentTask struct {
	document Document
	ctx      context.Context
	task     pond.ResultTask[ir.Facts]
	failed   bool
}

// buildWork is a completion barrier for one admission. A coordinator may
// combine several admissions into one atomic graph publication.
type buildWork struct {
	done   chan struct{}
	report analysis.GraphReport
	err    error
}

type mappedTask[A, B any] struct {
	source  pond.ResultTask[A]
	project func(A) (B, error)
}

func (t mappedTask[A, B]) Done() <-chan struct{} { return t.source.Done() }

func (t mappedTask[A, B]) Wait() (B, error) {
	value, err := t.source.Wait()
	if err != nil {
		var zero B
		return zero, err
	}
	return t.project(value)
}

// A public task preserves the pooled task identity across repeated lookups.
type factsTask struct{ pond.ResultTask[ir.Facts] }

func (t factsTask) Wait() (Facts, error) {
	raw, err := t.ResultTask.Wait()
	if err != nil {
		return Facts{}, err
	}
	return projectFacts(raw)
}

// AddDocument queues one source document and returns its detached extraction
// result. The graph builds independently; Wait observes publication when a
// caller needs a complete report for the submitted workset.
func (g *batchQueue) AddDocument(ctx context.Context, document Document) pond.ResultTask[Facts] {
	tasks, err := g.enqueueDocuments(ctx, document)
	if err != nil {
		return completedTask[Facts]{Err: err}
	}
	return factsTask{tasks[0]}
}

// GetDocument returns the extraction task for an already submitted Document ID.
// It reports ErrDocumentNotFound when no result exists for the ID; it never
// starts extraction implicitly. The task can be awaited without waiting for
// the complete graph.
func (g *batchQueue) GetDocument(id string) (pond.ResultTask[Facts], error) {
	g.asyncMu.Lock()
	defer g.asyncMu.Unlock()
	entry, ok := g.documentTasks[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, id)
	}
	return factsTask{entry.task}, nil
}

// FindAsync projects declarations from an already submitted document as soon
// as its extraction completes. These detached nodes do not imply that cross-
// document relations or the queryable graph have been published.
func (g *batchQueue) FindAsync(path string, kind pkg.NodeKind, qualifiedName string) (pond.ResultTask[[]pkg.Node], bool) {
	task, err := g.GetDocument(graph.DocumentID(path))
	if err != nil {
		return nil, false
	}
	return mappedTask[Facts, []pkg.Node]{source: task, project: func(facts Facts) ([]pkg.Node, error) {
		nodes := make([]pkg.Node, 0)
		for _, d := range facts.Declarations {
			if kind != "" && d.Kind != kind || qualifiedName != "" && d.QualifiedName != qualifiedName {
				continue
			}
			nodes = append(nodes, pkg.Node{
				ID:   identity.DeclarationKey{Path: path, Kind: d.Kind, QualifiedName: d.QualifiedName, Start: d.Location.StartByte}.ID(),
				Kind: d.Kind, Name: d.Name, QualifiedName: d.QualifiedName,
				Language: facts.Language, Location: &d.Location, NameLocation: d.NameLocation,
				Markers: d.Markers, Documentation: d.Documentation, Signature: d.Signature, SignatureLocation: d.SignatureLocation,
			})
		}
		return nodes, nil
	}}, true
}

func (g *batchQueue) enqueueDocuments(ctx context.Context, documents ...Document) ([]pond.ResultTask[ir.Facts], error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.asyncMu.Lock()
	defer g.asyncMu.Unlock()

	previous := len(g.pending)
	tasks, err := g.submitExtractions(ctx, documents, g.extract)
	if err != nil {
		return nil, err
	}
	if len(g.pending) > previous {
		work := &buildWork{done: make(chan struct{})}
		g.pendingWorks = append(g.pendingWorks, work)
		g.latestWork = work
		if !g.building {
			g.building = true
			go g.buildQueued()
		}
	}
	return tasks, nil
}

// submitExtractions validates the entire batch and queues one task per new
// document. The caller owns the queue or holds asyncMu.
func (g *batchQueue) submitExtractions(ctx context.Context, documents []Document, extract func(context.Context, Document) (ir.Facts, error)) ([]pond.ResultTask[ir.Facts], error) {
	seen := make(map[string]Document, len(documents))
	g.mu.RLock()
	for _, document := range documents {
		if err := document.validate(); err != nil {
			g.mu.RUnlock()
			return nil, err
		}
		if old, ok := seen[document.Path]; ok && !document.same(old) {
			g.mu.RUnlock()
			return nil, fmt.Errorf("%w: %s", ErrSnapshotChanged, document.Path)
		}
		if old, ok := g.documentTasks[document.ID()]; ok && !old.failed && !document.same(old.document) {
			g.mu.RUnlock()
			return nil, fmt.Errorf("%w: %s", ErrSnapshotChanged, document.Path)
		}
		if old, ok := g.sources.Files[document.Path]; ok && !document.matches(old) {
			g.mu.RUnlock()
			return nil, fmt.Errorf("%w: %s", ErrSnapshotChanged, document.Path)
		}
		seen[document.Path] = document
	}
	for _, task := range g.documentTasks {
		if !task.failed {
			seen[task.document.Path] = task.document
		}
	}
	for name, doc := range seen {
		if err := checkBoundary(g.sources.Files, name, doc.isLink()); err != nil {
			g.mu.RUnlock()
			return nil, err
		}
	}
	boundaryErr := validateDocumentBoundaries(seen)
	g.mu.RUnlock()
	if boundaryErr != nil {
		return nil, boundaryErr
	}

	tasks := make([]pond.ResultTask[ir.Facts], 0, len(documents))
	for _, document := range documents {
		if old, ok := g.documentTasks[document.ID()]; ok && !old.failed {
			tasks = append(tasks, old.task)
			continue
		}
		if g.asyncPool == nil {
			g.asyncPool = pond.NewResultPool[ir.Facts](g.opts.Resources.Concurrency, pond.WithQueueSize(2*g.opts.Resources.Concurrency))
		}
		if g.pendingWorkers == nil {
			g.pendingWorkers = &sync.WaitGroup{}
		}
		owned := Document{Path: document.Path, Content: bytes.Clone(document.Content), Gitlink: document.Gitlink, Symlink: document.Symlink}
		workers := g.pendingWorkers
		workers.Add(1)
		task := g.asyncPool.SubmitErr(func() (ir.Facts, error) {
			defer workers.Done()
			return extract(ctx, owned)
		})
		g.documentTasks[owned.ID()] = documentTask{document: owned, ctx: ctx, task: task}
		g.pending = append(g.pending, owned)
		tasks = append(tasks, task)
	}
	return tasks, nil
}

// A failed parse produces a diagnostic and consumes no admitted source budget.
// +link=component://docs/ir/README.md#跨进程复用
func (entry documentTask) collect(parseFailures map[string]error, prepared map[string]ir.Facts) error {
	facts, err := entry.task.Wait()
	if err != nil {
		parseFailures[entry.document.Path] = err
		return entry.ctx.Err()
	}
	prepared[entry.document.Path] = facts
	return nil
}

// A private batch has no exploration readers. Trim the returned value only,
// leaving the extractor's shared cache available for other analysis levels.
// +link=component://docs/ir/README.md#事实的生命周期
func (g *batchQueue) extractForAnalysis(ctx context.Context, doc Document) (ir.Facts, error) {
	if g.excludedMaterial(doc) != "" || !g.parsesDocument(doc) {
		return documentFacts(doc), nil
	}
	f, err := g.extractOrReuse(ctx, doc)
	if err != nil {
		return ir.Facts{}, err
	}
	f.Statements = nil
	if g.opts.Level == analysis.O0 {
		f.StructuredFlow = nil
		f.Values = nil
		f.MemberReceivers = nil
		f.Predeclared = nil
	}
	return f, nil
}

// Admission waits for all readers of the scan before transferring facts.
// Preserve the complete immutable extraction for other analysis levels.
func (g *batchQueue) extractOrReuse(ctx context.Context, doc Document) (ir.Facts, error) {
	if scan := g.sources.Scan; scan != nil {
		if f := scan.Facts(doc.Path); f != nil {
			if !doc.matches(*f) {
				return ir.Facts{}, fmt.Errorf("%w: %s", ErrSnapshotChanged, doc.Path)
			}
			return g.opts.ExtractionCache.intern(doc.Key(), *f), nil
		}
	}
	return g.extractor.extract(ctx, extractionInput{document: doc, transient: g.cacheReadOnly})
}

// stageBatch joins one private batch for Analyze, Compile or a checkpoint.
func (g *batchQueue) stageBatch(ctx context.Context, documents []Document) error {
	if _, err := g.submitExtractions(ctx, documents, g.extractForAnalysis); err != nil {
		return err
	}
	if g.asyncPool == nil {
		return ctx.Err()
	}
	g.asyncPool.StopAndWait()
	parseFailures := make(map[string]error)
	prepared := make(map[string]ir.Facts, len(g.pending))
	for _, doc := range g.pending {
		if err := g.documentTasks[doc.ID()].collect(parseFailures, prepared); err != nil {
			return err
		}
	}
	return g.stageDocuments(ctx, g.pending, g.sources, g.failures, g.sourceBytes, parseFailures, prepared)
}

// buildQueued continuously consumes admitted batches. Parsing remains bounded
// by one pool; only the coordinator assembles and publishes graph state.
func (g *batchQueue) buildQueued() {
	for {
		g.asyncMu.Lock()
		if len(g.pending) == 0 {
			// All admitted workers have been joined before their build completes.
			// Stop the idle pool while admission is locked, then release it.
			if g.asyncPool != nil {
				g.asyncPool.StopAndWait()
				g.asyncPool = nil
			}
			g.building = false
			g.asyncMu.Unlock()
			return
		}
		g.asyncMu.Unlock()

		report, err, works := g.buildAvailable()
		for _, work := range works {
			work.report, work.err = report.Clone(), err
			close(work.done)
		}
	}
}

// buildAvailable joins the current extraction work and any admissions that
// arrive while it is running. This coalesces bursts of AddDocument calls
// without making Wait responsible for triggering or batching graph builds.
func (g *batchQueue) buildAvailable() (analysis.GraphReport, error, []*buildWork) {
	var documents []Document
	var works []*buildWork
	parseFailures := make(map[string]error)
	prepared := make(map[string]ir.Facts)
	var canceled error
	var ctx context.Context
	var cancel context.CancelFunc
	var stops []func() bool
	defer func() {
		for _, stop := range stops {
			stop()
		}
	}()

	for {
		g.asyncMu.Lock()
		if len(g.pending) == 0 {
			g.asyncMu.Unlock()
			break
		}
		batch := g.pending
		workers := g.pendingWorkers
		works = append(works, g.pendingWorks...)
		tasks := make([]documentTask, len(batch))
		for i, document := range batch {
			tasks[i] = g.documentTasks[document.ID()]
		}
		g.pending, g.pendingWorkers, g.pendingWorks = nil, nil, nil
		g.asyncMu.Unlock()

		if ctx == nil {
			// Wait's context is only a wait deadline. Source contexts own
			// cancellation of the atomic background publication.
			ctx, cancel = context.WithCancel(context.WithoutCancel(tasks[0].ctx))
			defer cancel()
		}
		for _, entry := range tasks {
			stops = append(stops, context.AfterFunc(entry.ctx, cancel))
		}
		documents = append(documents, batch...)
		for _, entry := range tasks {
			if err := entry.collect(parseFailures, prepared); err != nil {
				canceled = err
			}
		}
		// ResultTask can resolve on cancellation before its parser exits.
		workers.Wait()
		// A steady producer must not postpone publication indefinitely.
		// Never split one AddDocuments admission across publications.
		if len(documents) >= g.opts.MaxDocuments {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		g.markFailedTasks(documents)
		return g.Report(), err, works
	}
	if canceled != nil {
		g.markFailedTasks(documents)
		return g.Report(), canceled, works
	}
	report, err := g.addPrepared(ctx, parseFailures, prepared, documents...)
	if err != nil {
		g.markFailedTasks(documents)
		return report, err, works
	}
	g.markFailedPaths(parseFailures)
	return report, nil, works
}

// Wait waits for graph publication of all documents admitted before the call.
// Later admissions may share that publication and appear in its report. Wait
// never starts extraction, assembly or publication; canceling ctx only ends
// this wait.
// +spec=`Submission drives graph construction; Wait only waits for its completion`
func (g *batchQueue) Wait(ctx context.Context) (analysis.GraphReport, error) {
	if err := ctx.Err(); err != nil {
		return g.Report(), err
	}
	g.asyncMu.Lock()
	work := g.latestWork
	g.asyncMu.Unlock()
	if work == nil {
		return g.Report(), nil
	}
	select {
	case <-ctx.Done():
		return g.Report(), ctx.Err()
	case <-work.done:
		if err := ctx.Err(); err != nil {
			return g.Report(), err
		}
		return work.report.Clone(), work.err
	}
}

func (g *batchQueue) markFailedTasks(documents []Document) {
	g.asyncMu.Lock()
	defer g.asyncMu.Unlock()
	for _, document := range documents {
		entry := g.documentTasks[document.ID()]
		entry.failed = true
		g.documentTasks[document.ID()] = entry
	}
}

func (g *batchQueue) markFailedPaths(failures map[string]error) {
	g.asyncMu.Lock()
	defer g.asyncMu.Unlock()
	for path := range failures {
		id := graph.DocumentID(path)
		entry := g.documentTasks[id]
		entry.failed = true
		g.documentTasks[id] = entry
	}
}

// AddDocuments validates a batch before submission and starts background construction.
func (g *batchQueue) AddDocuments(ctx context.Context, documents ...Document) error {
	_, err := g.enqueueDocuments(ctx, documents...)
	return err
}

// factCacheEntry keys extracted facts by content identity, so a cache hit
// cannot confuse two different sources sharing one logical path.
type factCacheEntry struct {
	key   MaterialKey
	facts ir.Facts
}

// Extract returns detached source facts for one document without publishing
// graph state. Results are cached by path and content identity: a later
// AddDocuments of the same path and content reuses them instead of parsing
// again, and facts of already loaded documents are projected without parsing.
// Source documents without a registered adapter yield file-level facts carrying an
// unsupported_language issue, mirroring how AddDocuments records them.
// Links yield only their path and target or commit, without attempting language parsing.
// +spec=`Exploration extraction never reparses identical snapshot content`
func (g *batchQueue) Extract(ctx context.Context, document Document) (Facts, error) {
	facts, err := g.extract(ctx, document)
	if err != nil {
		return Facts{}, err
	}
	return projectFacts(facts)
}

// +spec=Build tasks retain only the frontend IR. Each public Wait projects a fresh, detached view.
// +link=component://docs/analysis.md
func (g *batchQueue) extract(ctx context.Context, document Document) (ir.Facts, error) {
	if err := ctx.Err(); err != nil {
		return ir.Facts{}, err
	}
	if err := document.validate(); err != nil {
		return ir.Facts{}, err
	}
	if g.excludedMaterial(document) != "" {
		return documentFacts(document), nil
	}
	if document.size() > g.opts.MaxDocumentBytes {
		return ir.Facts{}, fmt.Errorf("%w: file %s exceeds byte limit", ErrBuildBudget, document.Path)
	}
	if !g.parsesDocument(document) {
		return documentFacts(document), nil
	}
	input := extractionInput{document: document}
	key := input.Key()
	g.factCacheMu.Lock()
	entry, cached := g.factCache[document.Path]
	g.factCacheMu.Unlock()
	if cached && entry.key == key {
		return entry.facts, nil
	}
	g.mu.RLock()
	staged, loaded := g.sources.Files[document.Path]
	g.mu.RUnlock()
	if loaded && document.matches(staged) {
		return staged, nil
	}
	facts, err := g.extractor.extract(ctx, input)
	if err != nil {
		return ir.Facts{}, err
	}
	if err := ctx.Err(); err != nil {
		return ir.Facts{}, err
	}
	g.factCacheMu.Lock()
	g.factCache[document.Path] = factCacheEntry{key: key, facts: facts}
	g.factCacheMu.Unlock()
	return facts, nil
}

// cachedFacts returns a cached extraction for identical content and consumes
// the entry: once staged, the graph's retained facts become the authoritative
// copy, so the cache stays bounded to explored-but-not-yet-added documents.
func (g *batchQueue) cachedFacts(document Document) (ir.Facts, bool) {
	g.factCacheMu.Lock()
	defer g.factCacheMu.Unlock()
	entry, ok := g.factCache[document.Path]
	// The path already selected the entry. Compare the owned payload
	// directly instead of hashing a second time during admission.
	if !ok || !document.matches(entry.facts) {
		return ir.Facts{}, false
	}
	delete(g.factCache, document.Path)
	return entry.facts, true
}

// stageDocuments reserves capacity for each extraction window before starting
// workers. Failed parses release their reservations before the next window, so
// parallelism does not change which documents fit the existing source budget.
// Documents without a registered adapter are staged as file-level facts without
// parsing; the file still enters the graph and the coverage gap stays visible
// as an unsupported_language issue on that file.
// +spec=`Workers own independent extraction results and never mutate graph maps`
func (g *batchQueue) stageDocuments(ctx context.Context, documents []Document, staged *ir.Graph, failures map[string]pkg.Diagnostic, total int64, parseFailures map[string]error, prepared map[string]ir.Facts) error {
	for next := 0; next < len(documents); {
		batch := make([]Document, 0, min(g.opts.Resources.Concurrency, len(documents)-next))
		var reserved int64
		for next < len(documents) && len(batch) < g.opts.Resources.Concurrency {
			if err := ctx.Err(); err != nil {
				return err
			}
			document := documents[next]
			name, data := document.Path, document.Content
			issue := func(code, message string) {
				failures[name] = pkg.Diagnostic{Code: code, Message: message, Subject: pkg.DocumentSubject,
					Location: emission.Location(frontend.DocumentOnly(name, data).SourceFile(), ir.Span{End: len(data)})}
			}
			if !g.allowed(name) {
				issue("out_of_scope", "file is outside allowed scope")
				next++
				continue
			}
			if reason := g.excludedMaterial(document); reason != "" {
				issue("excluded_material", reason)
				next++
				continue
			}
			if document.size() > g.opts.MaxDocumentBytes {
				return fmt.Errorf("%w: file %s exceeds byte limit", ErrBuildBudget, name)
			}
			if old, exists := staged.Files[name]; exists {
				if !document.matches(old) {
					return fmt.Errorf("%w: %s", ErrSnapshotChanged, name)
				}
				delete(failures, name)
				next++
				continue
			}
			if parseErr, failed := parseFailures[name]; failed {
				issue("parse_error", parseErr.Error())
				next++
				continue
			}
			var budgetErr error
			if len(staged.Files)+len(batch) >= g.opts.MaxDocuments {
				budgetErr = fmt.Errorf("%w: file limit %d", ErrBuildBudget, g.opts.MaxDocuments)
			} else if document.size() > g.opts.MaxSourceBytes-total-reserved {
				budgetErr = fmt.Errorf("%w: source byte limit", ErrBuildBudget)
			}
			if budgetErr != nil {
				if len(batch) == 0 {
					return budgetErr
				}
				// Pending parses may fail and free capacity. Finish them before
				// deciding whether this document exceeds the batch's budget.
				break
			}
			// Extraction results are passed directly across the phase boundary.
			facts, ok := prepared[name]
			if !ok {
				facts, ok = g.cachedFacts(document)
			} else {
				g.cachedFacts(document) // Release exploration retention after admission.
			}
			if ok {
				g.admit(staged, facts)
				total += document.size()
				next++
				continue
			}
			batch = append(batch, document)
			reserved += document.size()
			next++
		}
		results := g.extractBatch(ctx, batch)
		if err := ctx.Err(); err != nil {
			return err
		}
		// Merge in input order, independent of worker completion order. Assembly
		// and cross-document resolution only begin after all windows finish.
		for i, result := range results {
			name := batch[i].Path
			if result.err != nil {
				failures[name] = pkg.Diagnostic{Code: "parse_error", Message: result.err.Error(), Subject: pkg.DocumentSubject,
					Location: emission.Location(frontend.DocumentOnly(name, batch[i].Content).SourceFile(), ir.Span{End: len(batch[i].Content)})}
				continue
			}
			g.admit(staged, result.facts)
			total += int64(len(result.facts.Source) + len(result.facts.Gitlink) + len(result.facts.Symlink))
			delete(failures, name)
		}
	}
	return ctx.Err()
}

type extractionResult struct {
	facts ir.Facts
	err   error
}

func (g *batchQueue) extractBatch(ctx context.Context, documents []Document) []extractionResult {
	results := make([]extractionResult, len(documents))
	run := func(i int) {
		if err := ctx.Err(); err != nil {
			results[i].err = err
			return
		}
		document := documents[i]
		if !g.parsesDocument(document) {
			results[i].facts = documentFacts(document)
			return
		}
		results[i].facts, results[i].err = g.extractor.extract(ctx, extractionInput{document: document})
	}
	if len(documents) == 1 {
		run(0)
		return results
	}
	var workers sync.WaitGroup
	for i := range documents {
		workers.Go(func() { run(i) })
	}
	// Parsers have individual timeouts. Join workers even on cancellation so no
	// parser, AST or source copy outlives this extraction window.
	workers.Wait()
	return results
}

// addPrepared publishes one explicit document batch atomically. Successful
// asynchronous extractions are supplied explicitly; parse failures are
// supplied separately so the background queue does not retry them.
func (g *batchQueue) addPrepared(ctx context.Context, parseFailures map[string]error, prepared map[string]ir.Facts, documents ...Document) (analysis.GraphReport, error) {
	g.buildMu.Lock()
	defer g.buildMu.Unlock()
	if err := ctx.Err(); err != nil {
		return g.Report(), err
	}
	for _, document := range documents {
		if err := document.validate(); err != nil {
			return g.Report(), err
		}
	}
	staged := g.sources.StageSources()
	failures := maps.Clone(g.failures)
	if err := g.stageDocuments(ctx, documents, staged, failures, g.sourceBytes, parseFailures, prepared); err != nil {
		return g.Report(), err
	}
	result, err := g.evaluate(ctx, staged.ForkSources(), failures)
	if err != nil {
		return g.Report(), err
	}
	// Publish only after the complete batch, including all edge properties, exists.
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sources, g.failures = staged, failures
	g.sourceBytes = 0
	for _, f := range staged.Files {
		g.sourceBytes += int64(len(f.Source) + len(f.Gitlink) + len(f.Symlink))
	}
	g.result = result
	return result.Report(), nil
}
