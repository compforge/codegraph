package codegraph

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
)

// Snapshot lists the material accessible through one DocumentSource.
// Paths are slash-separated and relative to the checkout. Components
// supply ownership and language context even before their files are read.
type Snapshot struct {
	ID         string
	Documents  []string
	Components []Component
}

// DocumentSource reads a single immutable snapshot. A successful result
// must match the requested path. Returned bytes must stay immutable until Analyze returns.
type DocumentSource interface {
	ReadDocument(context.Context, string) (Document, error)
}

// Session shares extraction facts across independent analyses of one snapshot.
// Each request binds its own input set. Release waits for an active analysis.
type Session struct {
	mu      sync.Mutex
	config  analysisConfig
	source  DocumentSource
	catalog snapshotPaths
	seen    map[string]MaterialKey
}

// NewSession indexes paths without reading source bytes. Options.Scope is
// a fixed upper bound. An AnalysisRequest may further restrict that scope.
func NewSession(snapshot Snapshot, source DocumentSource, opts Options) (*Session, error) {
	if source == nil {
		return nil, errors.New("document source is required")
	}
	if len(opts.Components) != 0 {
		return nil, errors.New("supply session components in Snapshot")
	}
	opts.Components = snapshot.Components
	catalog := make(snapshotPaths, len(snapshot.Documents))
	for _, name := range snapshot.Documents {
		if !fs.ValidPath(name) || name == "." || catalog[name] == DocumentNodeKind {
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
	return &Session{config: config, source: source, catalog: catalog, seen: make(map[string]MaterialKey)}, nil
}

// Release drops session-owned references. Caller-owned caches and published
// graphs remain valid. A released session cannot start another analysis.
func (s *Session) Release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.config = analysisConfig{}
	s.source = nil
	s.catalog = nil
	s.seen = nil
}

// Analyze resolves the request against the session snapshot. Only a successful
// analysis publishes a graph. The session never retains a request's bindings.
// +link=component://docs/analysis.md#同一快照上的多次请求
func (s *Session) Analyze(ctx context.Context, req AnalysisRequest) (*Graph, AnalysisReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, AnalysisReport{}, err
	}
	if s.source == nil {
		return nil, AnalysisReport{}, errors.New("analysis session released")
	}
	config := s.config
	if req.Level != "" {
		if err := validateLevel(req.Level); err != nil {
			return nil, AnalysisReport{}, err
		}
		config.opts.Level = req.Level
	}
	names, err := s.selectDocuments(ctx, req)
	if err != nil {
		return nil, AnalysisReport{}, err
	}
	b, err := config.newBatch()
	if err != nil {
		return nil, AnalysisReport{}, err
	}
	docs := make([]Document, 0, len(names))
	var size int64
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, b.Report(), err
		}
		doc, err := s.readDocument(ctx, name, config.opts.MaxSourceBytes-size)
		if err != nil {
			return nil, b.Report(), err
		}
		size += doc.size()
		docs = append(docs, doc)
	}
	return b.analyzeDocuments(ctx, docs)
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
