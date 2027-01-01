package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Batch admits document nodes and facts for one snapshot and publishes a new
// immutable Graph on each successful Analyze. Failed attempts leave Result intact.
// Snapshot-specific binding is never cached in Facts or Extractor.
type Batch struct {
	analysisConfig
	mu            sync.RWMutex
	buildMu       sync.Mutex
	sources       *ir.Graph
	cacheReadOnly bool
	sourceBytes   int64
	failures      map[string]pkg.Diagnostic
	result        *graph.Graph
	// Document extraction scheduling has an independent, lazy lifetime.
	queueOnce sync.Once
	queue     *batchQueue
	queueErr  error
}

// NewBatch collects material supplied explicitly by the caller.
func NewBatch(snapshot string, opts Options) (*Batch, error) {
	config, err := prepareAnalysis(snapshot, opts)
	if err != nil {
		return nil, err
	}
	return config.newBatch()
}

// analysisConfig detaches mutable input from the caller once per snapshot.
type analysisConfig struct {
	snapshot   string
	opts       Options
	tagMatcher *TagMatcher
	resolution ir.ResolutionContext
}

func prepareAnalysis(snapshot string, opts Options) (analysisConfig, error) {
	if snapshot == "" {
		return analysisConfig{}, errors.New("snapshot identity is required")
	}
	if err := defaults(&opts); err != nil {
		return analysisConfig{}, err
	}
	resolution, err := compileResolution(opts.Components, opts.Imports, opts.Resources.MaxEvidence)
	if err != nil {
		return analysisConfig{}, err
	}
	tagMatcher, err := NewTagMatcher(opts.TagRules)
	if err != nil {
		return analysisConfig{}, err
	}
	if err := validateResourceRules(opts.ResourceReferences, opts.Resources.Analysis.Evidence); err != nil {
		return analysisConfig{}, err
	}
	opts.ResourceReferences = append([]ResourceReferenceRule(nil), opts.ResourceReferences...)
	opts.Admission = cloneAdmission(opts.Admission)
	tagMatcher = tagMatcher.WithLookup(opts.TagLookup)
	opts.TagLookup = nil
	opts.TagRules = nil // Only the detached compiled rules are used after construction.
	opts.Components, opts.Imports = nil, nil
	return analysisConfig{snapshot: snapshot, opts: opts, tagMatcher: tagMatcher, resolution: resolution}, nil
}

func (c analysisConfig) newBatch() (*Batch, error) {
	scope := ir.AnalysisScope{Resolution: c.resolution.WithGoModule(c.opts.ModulePath), DocumentTags: make(map[string][]Tag)}
	b := &Batch{analysisConfig: c, sources: ir.NewSources(scope), failures: map[string]pkg.Diagnostic{}}
	var err error
	input := c.opts.publicationInput(analysis.GraphReport{Snapshot: c.snapshot, Documents: []string{}})
	b.result, err = graph.New(context.Background(), emission.Output{}, input.Report, input.queryOptions(), time.Time{})
	return b, err
}

// Add atomically admits extracted material. No parser or query engine runs here.
// Identical versions are idempotent; changing a path's content requires a new batch.
// +spec=Material exclusion cannot hide identity changes to admitted or staged paths.
func (b *Batch) Add(facts ...Facts) error {
	b.buildMu.Lock()
	defer b.buildMu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	staged := make(map[string]ir.Facts, len(facts))
	excluded := map[string]pkg.Diagnostic{}
	total := b.sourceBytes
	for _, f := range facts {
		if f.raw == nil {
			return fmt.Errorf("facts must be produced by an Extractor")
		}
		raw := *f.raw
		doc := Document{Path: raw.Path, Content: raw.Source, Gitlink: raw.Gitlink, Symlink: raw.Symlink}
		if !b.allowed(raw.Path) {
			return fmt.Errorf("facts %s are outside allowed scope", raw.Path)
		}
		old, ok := staged[raw.Path]
		if !ok {
			old, ok = b.sources.Files[raw.Path]
		}
		if ok {
			if !doc.matches(old) {
				return fmt.Errorf("%w: %s", ErrSnapshotChanged, raw.Path)
			}
			continue
		}
		if reason := b.excludedMaterial(doc); reason != "" {
			excluded[raw.Path] = pkg.Diagnostic{Code: "excluded_material", Message: reason, Subject: pkg.DocumentSubject, Location: emission.Location(raw.SourceFile(), ir.Span{End: len(raw.Source)})}
			continue
		}
		if doc.size() > b.opts.MaxDocumentBytes || len(b.sources.Files)+len(staged) >= b.opts.MaxDocuments || doc.size() > b.opts.MaxSourceBytes-total {
			return fmt.Errorf("%w: %s", ErrBuildBudget, raw.Path)
		}
		// Apply material policy to externally extracted facts before they
		// become visible to discovery. The extraction cache stays complete.
		if !b.parsesDocument(doc) {
			raw = documentFacts(doc)
		}
		staged[raw.Path] = raw
		total += doc.size()
	}
	for name, f := range staged {
		link := f.Gitlink != "" || f.Symlink != ""
		if err := checkBoundary(b.sources.Files, name, link); err != nil {
			return err
		}
		if err := checkBoundary(staged, name, link); err != nil {
			return err
		}
	}
	for _, f := range staged {
		b.admit(b.sources, f)
	}
	b.sourceBytes = total
	for p := range staged {
		delete(b.failures, p)
		delete(excluded, p)
	}
	for p, d := range excluded {
		b.failures[p] = d
	}
	return nil
}

// admit associates policy-dependent tags with this graph's document.
// The extractor may share its immutable facts across different tag policies.
// +link=component://docs/ir/README.md#事实的生命周期
func (b *Batch) admit(g *ir.Graph, f ir.Facts) {
	g.AddDocument(f)
	g.Scope.DocumentTags[f.Path] = b.tagMatcher.DocumentTags(Document{Path: f.Path, Content: f.Source, Gitlink: f.Gitlink, Symlink: f.Symlink})
}

// Each wave may contain only one import. Check its ancestors without
// copying and sorting all prior inputs. Only a link can hide descendants.
func checkBoundary(files map[string]ir.Facts, name string, link bool) error {
	if len(files) == 0 {
		return nil
	}
	for parent := path.Dir(name); ; parent = path.Dir(parent) {
		if f, ok := files[parent]; ok && (f.Gitlink != "" || f.Symlink != "") {
			return fmt.Errorf("document %s is inside link entry %s", name, parent)
		}
		if parent == "." {
			break
		}
	}
	if link {
		for p := range files {
			if strings.HasPrefix(p, name+"/") {
				return fmt.Errorf("link %s contains document %s", name, p)
			}
		}
	}
	return nil
}

// AddFailure retains a document-local extraction gap without inventing facts.
// The caller must not pass context cancellation as a local parse failure.
func (b *Batch) AddFailure(doc Document, failure error) error {
	if err := doc.validate(); err != nil {
		return err
	}
	if failure == nil {
		return errors.New("extraction failure is required")
	}
	if errors.Is(failure, ErrBuildBudget) || errors.Is(failure, context.Canceled) || errors.Is(failure, context.DeadlineExceeded) {
		return failure
	}
	b.buildMu.Lock()
	defer b.buildMu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.sources.Files[doc.Path]; ok {
		return fmt.Errorf("facts already admitted for %s", doc.Path)
	}
	if !b.allowed(doc.Path) {
		return fmt.Errorf("document %s is outside allowed scope", doc.Path)
	}
	if doc.size() > b.opts.MaxDocumentBytes {
		return fmt.Errorf("%w: %s", ErrBuildBudget, doc.Path)
	}
	b.failures[doc.Path] = pkg.Diagnostic{Code: "parse_error", Message: failure.Error(), Subject: pkg.DocumentSubject, Location: emission.Location(frontend.DocumentOnly(doc.Path, doc.Content).SourceFile(), ir.Span{End: len(doc.Content)})}
	return nil
}

// Analyze runs Organize, Bind and Resolve using only admitted facts. A caller can
// keep older results while adding more facts and publishing another result.
func (b *Batch) Analyze(ctx context.Context) (*graph.Graph, analysis.GraphReport, error) {
	b.buildMu.Lock()
	defer b.buildMu.Unlock()
	result, err := b.evaluate(ctx, b.sources.ForkSources(), b.failures)
	if err != nil {
		return nil, b.Report(), err
	}
	b.mu.Lock()
	b.result = result
	b.mu.Unlock()
	return result, result.Report(), nil
}

// Result is the last successful publication (initially an empty graph).
func (b *Batch) Result() *graph.Graph { b.mu.RLock(); defer b.mu.RUnlock(); return b.result }

func (b *Batch) Report() analysis.GraphReport { return b.Result().Report() }

// Options bounds a graph's build and query work. Zero values select finite defaults.
// Scope contains snapshot-relative, slash-separated document paths or directory prefixes.
// Empty Scope allows any relative path; documents are only analyzed when supplied.
type Options struct {
	// Level selects the analysis depth. An empty value selects O2.
	Level analysis.Level
	// Admission optionally selects parsed material and the published graph.
	// Nil preserves all supplied material and nodes produced by the chosen level.
	Admission *AdmissionPolicy
	// TagRules classifies Document and Directory paths without controlling parsing.
	// Nil selects BuiltinTagRules; an explicit empty slice disables all tags.
	TagRules []TagRule
	// TagLookup supplies stable snapshot path facts during admission and publication.
	TagLookup TagLookup
	// Components scope language evidence to the deepest owning root.
	Components []pkg.Component
	// Imports records per-occurrence decisions. An empty target list is authoritative.
	Imports []ImportResolution
	// ResourceReferences supplies explicit API semantics; nil enables none.
	ResourceReferences []ResourceReferenceRule
	// ExtractionCache optionally shares raw facts across snapshots; graph budgets
	// and relationship binding still apply independently to each Graph.
	ExtractionCache *ExtractionCache
	// Resources bounds extraction, analysis and publication at any level.
	Resources ResourcePolicy
	// ModulePath supplies the root Go module identity for package organization
	// and import resolution. More specific component modules win;
	// supplied go.mod declarations override same-root hints with diagnostics.
	ModulePath                       string
	Scope                            []string
	MaxDocuments                     int
	MaxDocumentBytes, MaxSourceBytes int64
	ParseTimeout, QueryTimeout       time.Duration
	MaxQueryHops, MaxResultRows      int
	MaxResultBytes                   int64
}

func defaults(o *Options) error {
	if o.Level == "" {
		o.Level = analysis.O2
	}
	if err := o.Level.Validate(); err != nil {
		return err
	}
	resources, err := o.Resources.Resolve()
	if err != nil {
		return err
	}
	o.Resources = resources
	for _, pair := range []struct {
		v   *int
		def int
	}{{&o.MaxDocuments, 256}, {&o.MaxQueryHops, 8}, {&o.MaxResultRows, 1000}} {
		if *pair.v < 0 {
			return errors.New("limits must not be negative")
		}
		if *pair.v == 0 {
			*pair.v = pair.def
		}
	}
	for _, pair := range []struct {
		v   *int64
		def int64
	}{{&o.MaxDocumentBytes, 2 << 20}, {&o.MaxSourceBytes, 32 << 20}, {&o.MaxResultBytes, 8 << 20}} {
		if *pair.v < 0 {
			return errors.New("limits must not be negative")
		}
		if *pair.v == 0 {
			*pair.v = pair.def
		}
	}
	if o.ParseTimeout < 0 || o.QueryTimeout < 0 {
		return errors.New("timeouts must not be negative")
	}
	if o.ParseTimeout == 0 {
		o.ParseTimeout = 2 * time.Second
	}
	if o.QueryTimeout == 0 {
		o.QueryTimeout = 5 * time.Second
	}
	o.Scope = append([]string(nil), o.Scope...)
	for _, p := range o.Scope {
		if !fs.ValidPath(p) {
			return fmt.Errorf("invalid scope %q", p)
		}
	}
	return nil
}

// ImportResolution identifies a lexical import occurrence and supplies its
// candidate module documents. Targets exclude merely incidental dependencies
// (for example Python ancestor initializers). Confidence caps every derived
// binding; it is required even when no target exists.
type ImportResolution struct {
	Document   string
	Import     FactImport
	Targets    []string
	Confidence pkg.Confidence
	Basis      string
}

// +spec=Component roots select evidence without restricting cross-component edges.
// +link=component://docs/analysis.md
func compileResolution(components []pkg.Component, imports []ImportResolution, limit int) (ir.ResolutionContext, error) {
	out, used, err := frontend.PrepareComponents(components, limit)
	if err != nil {
		return out, err
	}
	out.Imports = map[ir.ImportKey]ir.ImportResolution{}
	for _, entry := range imports {
		used += 1 + len(entry.Targets)
		if used > limit {
			return out, fmt.Errorf("%w: resolution context", ErrBuildBudget)
		}
		if !fs.ValidPath(entry.Document) || entry.Import.Location.StartByte < 0 || !entry.Confidence.Valid() {
			return out, fmt.Errorf("invalid import resolution for %q", entry.Document)
		}
		targets := make([]string, 0, len(entry.Targets))
		seen := map[string]bool{}
		for _, p := range entry.Targets {
			if !fs.ValidPath(p) {
				return out, fmt.Errorf("invalid import target %q", p)
			}
			if !seen[p] {
				targets = append(targets, p)
				seen[p] = true
			}
		}
		key := ir.ImportKey{Document: entry.Document, Start: entry.Import.Location.StartByte, Path: entry.Import.Path, From: entry.Import.From, Binding: entry.Import.Binding}
		if _, exists := out.Imports[key]; exists {
			return out, fmt.Errorf("duplicate import resolution for %s at %d", entry.Document, key.Start)
		}
		out.Imports[key] = ir.ImportResolution{
			ImportedNames: slices.Clone(entry.Import.Names), Targets: targets,
			Confidence: ir.Confidence(entry.Confidence), Basis: entry.Basis,
		}
	}
	return out, nil
}

// SetInputs replaces all component and import evidence for the next Analyze.
// An invalid update leaves the previous inputs and published graph intact.
func (b *Batch) SetInputs(components []pkg.Component, imports []ImportResolution) error {
	resolution, err := compileResolution(components, imports, b.opts.Resources.MaxEvidence)
	if err != nil {
		return err
	}
	b.buildMu.Lock()
	defer b.buildMu.Unlock()
	b.resolution = resolution
	// Replacing hints cannot erase declarations from admitted documents.
	scope := &b.sources.Scope
	resolution.Providers = scope.Resolution.Providers
	scope.Resolution = resolution.WithGoModule(b.opts.ModulePath)
	return nil
}

func (g *analysisConfig) allowed(p string) bool {
	for _, s := range g.opts.Scope {
		if s == "." || p == s || strings.HasPrefix(p, s+"/") {
			return true
		}
	}
	return len(g.opts.Scope) == 0
}

func (g *Batch) allowedDir(p string) bool { return g.allowed(p) }
