package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// DocumentSource reads a single immutable snapshot. A successful result
// must match the requested path. Returned bytes must stay immutable until the request returns.
type DocumentSource interface {
	ReadDocument(context.Context, string) (Document, error)
}

// Session shares extraction facts across independent analyses of one snapshot.
// All requests reuse cache hits. The analysis.All goal only admits new entries
// when the caller supplies Options.ExtractionCache. Release waits for active work.
type Session struct {
	gate       chan struct{}
	config     analysisConfig
	ownsCache  bool
	source     DocumentSource
	catalog    snapshotPaths
	seen       map[string]MaterialKey
	references *callerIndex
}

// NewSession indexes paths without reading source bytes. Options.Scope is
// a fixed upper bound. An analysis.Request may further restrict that scope.
func NewSession(snapshot analysis.Snapshot, source DocumentSource, opts Options) (*Session, error) {
	if source == nil {
		return nil, errors.New("document source is required")
	}
	if len(opts.Components) != 0 {
		return nil, errors.New("supply session components in analysis.Snapshot")
	}
	opts.Components = snapshot.Components
	catalog := make(snapshotPaths, len(snapshot.Documents))
	for _, name := range snapshot.Documents {
		if !fs.ValidPath(name) || name == "." || catalog[name] == pkg.DocumentNodeKind {
			return nil, fmt.Errorf("invalid or duplicate document path %q", name)
		}
		catalog.add(name)
	}
	if opts.TagLookup == nil {
		opts.TagLookup = catalog.lookup
	}
	config, err := prepareAnalysis(snapshot.ID, opts)
	if err != nil {
		return nil, err
	}
	if config.opts.ExtractionCache == nil {
		config.opts.ExtractionCache, err = NewExtractionCache(config.opts.MaxDocuments, config.opts.MaxSourceBytes)
		if err != nil {
			return nil, err
		}
	}
	return &Session{
		gate:      make(chan struct{}, 1),
		config:    config,
		ownsCache: opts.ExtractionCache == nil,
		source:    source,
		catalog:   catalog,
		seen:      make(map[string]MaterialKey),
	}, nil
}

// Release drops session-owned references. Caller-owned caches and published
// graphs remain valid. A released session cannot start another analysis.
func (s *Session) Release() {
	if s.gate == nil {
		return
	}
	s.gate <- struct{}{}
	defer func() { <-s.gate }()
	s.config = analysisConfig{}
	s.source = nil
	s.catalog = nil
	s.seen = nil
	s.references = nil
}

// Analyze returns the final graph and coverage of a request.
// On interruption it returns the error and the last graph published by
// this request, or nil if the first batch did not complete.
// +link=component://docs/analysis.md#分批发布
func (s *Session) Analyze(ctx context.Context, req analysis.Request) (*graph.Graph, analysis.Report, error) {
	return s.Stream(ctx, req, nil)
}

// Stream runs the same analysis as Analyze and invokes publish synchronously
// after each successful batch, before reading the next one. The callback can
// retain the graph and report. It must not reenter or release this session.
// +link=component://docs/analysis.md#分批发布
func (s *Session) Stream(ctx context.Context, req analysis.Request, publish func(*graph.Graph, analysis.Report)) (*graph.Graph, analysis.Report, error) {
	failed := analysis.Report{Goal: req.Goal, Status: analysis.Failed}
	if s.gate == nil {
		return nil, failed, errors.New("uninitialized analysis session")
	}
	// +spec=Cancellation while waiting for a session never interrupts its active request.
	// +link=component://docs/analysis.md#分批发布
	select {
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	case <-ctx.Done():
		return nil, failed, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, failed, err
	}
	if s.source == nil {
		return nil, failed, errors.New("analysis session released")
	}
	config := s.config
	if req.Level == "" {
		req.Level = config.opts.Level
	}
	if err := req.Validate(); err != nil {
		return nil, failed, err
	}
	config.opts.Level = req.Level
	b, err := config.newBatch()
	if err != nil {
		return nil, failed, err
	}
	// +spec=An exhaustive request can reuse warm facts without turning
	// the entire snapshot into a session cache. Explicit caches own admission.
	// +link=component://docs/analysis.md#同一快照上的多次请求
	b.cacheReadOnly = s.ownsCache && req.Goal == analysis.All
	e, err := s.newEvaluator(ctx, req, b)
	if err != nil {
		return nil, failed, err
	}
	return e.run(ctx, publish)
}

// A cached extraction includes the original immutable material. Remember
// only its key when the cache declines admission.
func (s *Session) readDocument(ctx context.Context, name string, remaining int64) (Document, error) {
	key, known := s.seen[name]
	if known {
		if f, ok := s.config.opts.ExtractionCache.get(key); ok {
			d := Document{Path: name, Content: f.Source, Symlink: f.Symlink, Gitlink: f.Gitlink}
			if d.size() > remaining {
				return Document{}, fmt.Errorf("%w: %s exceeds source byte limit", ErrBuildBudget, name)
			}
			return d, nil
		}
	}

	d, err := s.source.ReadDocument(ctx, name)
	if err != nil {
		return Document{}, fmt.Errorf("read document %q: %w", name, err)
	}
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	if d.Path != name {
		return Document{}, fmt.Errorf("%w: requested %q, got %q", ErrSnapshotChanged, name, d.Path)
	}
	if err := d.validate(); err != nil {
		return Document{}, err
	}
	if d.size() > s.config.opts.MaxDocumentBytes || d.size() > remaining {
		return Document{}, fmt.Errorf("%w: %s exceeds source byte limit", ErrBuildBudget, name)
	}
	current := d.Key()
	if known && key != current {
		return Document{}, fmt.Errorf("%w: %s", ErrSnapshotChanged, name)
	}
	s.seen[name] = current
	return d, nil
}
