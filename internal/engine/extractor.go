package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/alitto/pond/v2"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
)

// ExtractionOptions controls parser work independently of any graph snapshot.
// Cache is optional and caller-owned; a Facts value remains usable after eviction.
type ExtractionOptions struct {
	Concurrency      int
	MaxDocumentBytes int64
	ParseTimeout     time.Duration
	Cache            *ExtractionCache
}

// Extractor owns bounded parsing. It has no graph, binding or snapshot state.
// Extract and Submit may be called concurrently. No worker survives its task.
type Extractor struct {
	opts  ExtractionOptions
	slots chan struct{}
}

func NewExtractor(opts ExtractionOptions) (*Extractor, error) {
	if opts.Concurrency < 0 || opts.MaxDocumentBytes < 0 || opts.ParseTimeout < 0 {
		return nil, fmt.Errorf("extraction limits must not be negative")
	}
	if opts.Concurrency == 0 {
		opts.Concurrency = min(runtime.GOMAXPROCS(0), 4)
	}
	if opts.MaxDocumentBytes == 0 {
		opts.MaxDocumentBytes = 2 << 20
	}
	if opts.ParseTimeout == 0 {
		opts.ParseTimeout = 2 * time.Second
	}
	return &Extractor{opts: opts, slots: make(chan struct{}, opts.Concurrency)}, nil
}

func (e *Extractor) acquire(ctx context.Context, doc Document) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := doc.validate(); err != nil {
		return err
	}
	if doc.size() > e.opts.MaxDocumentBytes {
		return fmt.Errorf("%w: file %s exceeds byte limit", ErrBuildBudget, doc.Path)
	}
	select {
	case e.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// extractionInput lives for one request. Only cache users need to hash the
// source. A session lookup and a shared cache lookup reuse the same key.
type extractionInput struct {
	transient bool // Read cache hits without admitting new facts.
	document  Document
	key       MaterialKey
}

func (in *extractionInput) Key() MaterialKey {
	if in.key.Path == "" {
		in.key = in.document.Key()
	}
	return in.key
}

func (e *Extractor) extract(ctx context.Context, input extractionInput) (ir.Facts, error) {
	if err := e.acquire(ctx, input.document); err != nil {
		return ir.Facts{}, err
	}
	defer func() { <-e.slots }()
	return e.extractMaterial(ctx, input)
}

func (e *Extractor) Extract(ctx context.Context, doc Document) (Facts, error) {
	raw, err := e.extract(ctx, extractionInput{document: doc})
	if err != nil {
		return Facts{}, err
	}
	return projectFacts(raw)
}

type extractionTask struct {
	done chan struct{}
	raw  ir.Facts
	err  error
}

func (t *extractionTask) Done() <-chan struct{} { return t.done }

func (t *extractionTask) Wait() (Facts, error) {
	<-t.done
	if t.err != nil {
		return Facts{}, t.err
	}
	return projectFacts(t.raw)
}

// Submit copies admitted input bytes and starts extraction. Admission blocks
// when all parser slots are occupied; cancellation releases a blocked submitter.
// Wait joins the parser and returns a fresh view on every call.
func (e *Extractor) Submit(ctx context.Context, doc Document) pond.ResultTask[Facts] {
	if err := e.acquire(ctx, doc); err != nil {
		return completedTask[Facts]{Err: err}
	}
	doc.Content = bytes.Clone(doc.Content)
	task := &extractionTask{done: make(chan struct{})}
	go func() {
		defer close(task.done)
		defer func() { <-e.slots }()
		task.raw, task.err = e.extractMaterial(ctx, extractionInput{document: doc})
	}()
	return task
}

// ExtractionCache reuses detached single-document facts across Graphs. It never
// retains bound relationships or graph state. The caller owns its lifetime.
// It is safe for concurrent
// Graphs, but concurrent misses may extract independently.
// Capacity bounds retained document versions and their source bytes, not total
// heap usage. A full cache skips new entries without changing build behavior.
type ExtractionCache struct {
	mu                          sync.Mutex
	entries                     map[MaterialKey]ir.Facts
	maxDocuments                int
	maxSourceBytes, sourceBytes int64
}

const (
	defaultCacheDocuments   = 256
	defaultCacheSourceBytes = 32 << 20
)

// NewExtractionCache creates a bounded, in-memory extraction cache. Zero limits
// select 256 document versions and 32 MiB of source; negative limits are invalid.
func NewExtractionCache(maxDocuments int, maxSourceBytes int64) (*ExtractionCache, error) {
	if maxDocuments < 0 || maxSourceBytes < 0 {
		return nil, errors.New("cache limits must not be negative")
	}
	if maxDocuments == 0 {
		maxDocuments = defaultCacheDocuments
	}
	if maxSourceBytes == 0 {
		maxSourceBytes = defaultCacheSourceBytes
	}
	return &ExtractionCache{entries: map[MaterialKey]ir.Facts{}, maxDocuments: maxDocuments, maxSourceBytes: maxSourceBytes}, nil
}

func (c *ExtractionCache) get(key MaterialKey) (ir.Facts, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	facts, ok := c.entries[key]
	return facts, ok
}

// The first admission owns the shared backing arrays. Callers keep the same
// facts as later cache hits even when two extractions race.
// +link=component://docs/resource.md#单文档事实的存储
func (c *ExtractionCache) intern(key MaterialKey, facts ir.Facts) ir.Facts {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cached, exists := c.entries[key]; exists {
		return cached
	}
	size := facts.MaterialBytes()
	if len(c.entries) >= c.maxDocuments || size > c.maxSourceBytes-c.sourceBytes {
		return facts
	}
	// Declaration ordinals are assigned during traversal. Only pay for a
	// copy when at least a quarter of the retained array would be unused.
	if d := facts.Declarations; len(d)*4 <= cap(d)*3 {
		facts.Declarations = slices.Clone(d)
	}
	c.entries[key] = facts
	c.sourceBytes += size
	return facts
}

// extractMaterial owns classification and raw extraction only. Callers own
// admission, scheduling, and atomic publication.
func (g *Extractor) extractMaterial(ctx context.Context, input extractionInput) (ir.Facts, error) {
	if err := ctx.Err(); err != nil {
		return ir.Facts{}, err
	}
	document := input.document
	if g.opts.Cache != nil {
		if facts, ok := g.opts.Cache.get(input.Key()); ok {
			return facts, ctx.Err()
		}
	}
	var facts ir.Facts
	if document.isLink() {
		facts = documentFacts(document)
	} else if frontend.Detect(document.Path) == "" {
		facts = frontend.DocumentOnly(document.Path, bytes.Clone(document.Content))
		facts.Issues = append(facts.Issues, ir.Issue{Code: "unsupported_language", Message: "no language adapter for file", Subject: "document", Span: ir.Span{End: len(document.Content)}})
	} else {
		if parseObserver != nil {
			parseObserver(document.Path)
		}
		var err error
		facts, err = frontend.Extract(ctx, document.Path, bytes.Clone(document.Content), g.opts.ParseTimeout)
		if err != nil {
			return ir.Facts{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return ir.Facts{}, err
	}
	if g.opts.Cache != nil && !input.transient {
		facts = g.opts.Cache.intern(input.Key(), facts)
	}
	return facts, nil
}

type completedTask[T any] struct {
	Value T
	Err   error
}

var completed = func() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}()

func (t completedTask[T]) Done() <-chan struct{} { return completed }

func (t completedTask[T]) Wait() (T, error) { return t.Value, t.Err }

// parseObserver is test instrumentation; set only while no unrelated parser runs.
var parseObserver func(string)
