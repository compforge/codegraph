package codegraph

import (
	"context"

	"github.com/alitto/pond/v2"

	"github.com/compforge/codegraph/pkg/analysis"
)

// Analyze creates a graph from one explicit source-document batch. Document
// selection and source loading belong to the caller; this entrypoint never
// discovers additional files implicitly.
func Analyze(ctx context.Context, snapshot string, documents []Document, opts Options) (*Graph, analysis.GraphReport, error) {
	b, err := newDocumentBatch(snapshot, documents, opts)
	if err != nil {
		return nil, analysis.GraphReport{}, err
	}
	return b.analyzeDocuments(ctx, documents)
}

func (b *Batch) analyzeDocuments(ctx context.Context, documents []Document) (*Graph, analysis.GraphReport, error) {
	initial := b.Result()
	if err := ctx.Err(); err != nil {
		return nil, initial.Report(), err
	}
	if len(documents) == 0 {
		return initial, initial.Report(), nil
	}
	e, err := b.batchEngine(ctx, documents)
	if err != nil {
		return nil, initial.Report(), err
	}
	graph, err := e.analyze(ctx)
	if err != nil {
		return nil, initial.Report(), err
	}
	return graph, graph.Report(), nil
}

// +spec=One-shot builds finish extraction before analysis. Only an incremental Batch retains document tasks for later reads.
// +link=component://docs/engine.md
func (b *Batch) batchEngine(ctx context.Context, documents []Document) (*engine, error) {
	if err := b.stageBatch(ctx, documents); err != nil {
		return nil, err
	}
	return b.newEngine(b.documents, b.failures), nil
}

func (b *Batch) stageBatch(ctx context.Context, documents []Document) error {
	queue, err := newBatchQueue(b)
	if err != nil {
		return err
	}
	return queue.stageBatch(ctx, documents)
}

func newDocumentBatch(snapshot string, documents []Document, opts Options) (*Batch, error) {
	if opts.TagLookup == nil {
		opts.TagLookup = SnapshotTagLookup(documents)
	}
	return NewBatch(snapshot, opts)
}

// AddDocuments admits an explicit batch and starts background graph construction.
// The batch is validated before any document is admitted. It returns after
// submission; callers can use GetDocument or FindAsync for early facts, and
// Wait to wait for complete graph publication. Input bytes are copied.
func (b *Batch) AddDocuments(ctx context.Context, docs ...Document) error {
	s, err := b.documentQueue()
	if err != nil {
		return err
	}
	return s.AddDocuments(ctx, docs...)
}

// AddDocument queues one source document and returns its detached extraction
// result. The graph builds independently; Wait observes publication when a
// caller needs a complete report for the submitted workset.
func (b *Batch) AddDocument(ctx context.Context, doc Document) pond.ResultTask[Facts] {
	s, err := b.documentQueue()
	if err != nil {
		return completedTask[Facts]{Err: err}
	}
	return s.AddDocument(ctx, doc)
}

// Extract returns detached source facts for one document without publishing
// graph state. Results are cached by path and content identity: a later
// AddDocuments of the same path and content reuses them instead of parsing
// again, and facts of already loaded documents are projected without parsing.
// Source documents without a registered adapter yield file-level facts carrying an
// unsupported_language issue, mirroring how AddDocuments records them.
// Links yield only their path and target or commit, without attempting language parsing.
// +spec=`Exploration extraction never reparses identical snapshot content`
func (b *Batch) Extract(ctx context.Context, doc Document) (Facts, error) {
	s, err := b.documentQueue()
	if err != nil {
		return Facts{}, err
	}
	return s.Extract(ctx, doc)
}

// GetDocument returns the extraction task for an already submitted Document ID.
// It reports ErrDocumentNotFound when no result exists for the ID; it never
// starts extraction implicitly. The task can be awaited without waiting for
// the complete graph.
func (b *Batch) GetDocument(id string) (pond.ResultTask[Facts], error) {
	s, err := b.documentQueue()
	if err != nil {
		return nil, err
	}
	return s.GetDocument(id)
}

// FindAsync projects declarations from an already submitted document as soon
// as its extraction completes. These detached nodes do not imply that cross-
// document relations or the queryable graph have been published.
func (b *Batch) FindAsync(path string, kind NodeKind, name string) (pond.ResultTask[[]Node], bool) {
	s, err := b.documentQueue()
	if err != nil {
		return nil, false
	}
	return s.FindAsync(path, kind, name)
}

// Wait waits for graph publication of all documents admitted before the call.
// Later admissions may share that publication and appear in its report. Wait
// never starts extraction, assembly or publication; canceling ctx only ends
// this wait.
// +spec=`Submission drives graph construction; Wait only waits for its completion`
func (b *Batch) Wait(ctx context.Context) (analysis.GraphReport, error) {
	s, err := b.documentQueue()
	if err != nil {
		return b.Report(), err
	}
	return s.Wait(ctx)
}

func (b *Batch) documentQueue() (*batchQueue, error) {
	b.queueOnce.Do(func() { b.queue, b.queueErr = newBatchQueue(b) })
	return b.queue, b.queueErr
}
