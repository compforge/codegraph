package codegraph

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript"
	"github.com/compforge/codegraph/pkg"
)

// Builder collects complete Facts for one source snapshot and publishes a new
// immutable Graph on each successful Build. Failed builds leave Result intact.
// Snapshot-specific binding is never cached in Facts or Extractor.
type Builder struct {
	tagMatcher  *TagMatcher
	resolution  ir.ResolutionContext
	mu          sync.RWMutex
	buildMu     sync.Mutex
	snapshot    string
	opts        Options
	documents   map[string]ir.Facts
	sourceBytes int64
	failures    map[string]Diagnostic
	result      *Graph
	// Document extraction scheduling has an independent, lazy lifetime.
	sessionOnce sync.Once
	session     *session
	sessionErr  error
}

func NewBuilder(snapshot string, opts Options) (*Builder, error) {
	if snapshot == "" {
		return nil, errors.New("snapshot identity is required")
	}
	if err := defaults(&opts); err != nil {
		return nil, err
	}
	resolution, err := compileResolution(opts.ResolutionContext, opts.MaxEvidence)
	if err != nil {
		return nil, err
	}
	tagMatcher, err := NewTagMatcher(opts.TagRules)
	if err != nil {
		return nil, err
	}
	if err := validateResourceRules(opts.ResourceReferences, opts.Analysis.Evidence); err != nil {
		return nil, err
	}
	opts.ResourceReferences = append([]ResourceReferenceRule(nil), opts.ResourceReferences...)
	opts.Admission = cloneAdmission(opts.Admission)
	tagMatcher = tagMatcher.WithLookup(opts.TagLookup)
	opts.TagLookup = nil
	opts.TagRules = nil // Only the detached compiled rules are used after construction.
	opts.ResolutionContext = ResolutionContext{}
	b := &Builder{snapshot: snapshot, opts: opts, documents: map[string]ir.Facts{}, failures: map[string]Diagnostic{}}
	b.resolution = resolution
	b.tagMatcher = tagMatcher
	b.result, err = newGraph(context.Background(), snapshot, opts, map[string]Node{}, map[string]Relation{}, BuildReport{Snapshot: snapshot, Documents: []string{}})
	return b, err
}

// Add atomically admits extracted material. No parser or query engine runs here.
// Identical versions are idempotent; changing a path's content requires a new builder.
// +spec=Material exclusion cannot hide identity changes to admitted or staged paths.
func (b *Builder) Add(facts ...Facts) error {
	b.buildMu.Lock()
	defer b.buildMu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	staged := make(map[string]ir.Facts, len(facts))
	excluded := map[string]Diagnostic{}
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
			old, ok = b.documents[raw.Path]
		}
		if ok {
			if !doc.matches(old) {
				return fmt.Errorf("%w: %s", ErrSnapshotChanged, raw.Path)
			}
			continue
		}
		if reason := b.excludedMaterial(doc); reason != "" {
			excluded[raw.Path] = Diagnostic{Code: "excluded_material", Message: reason, Subject: DocumentSubject, Location: emission.Location(raw.SourceFile(), ir.Span{End: len(raw.Source)})}
			continue
		}
		if doc.size() > b.opts.MaxDocumentBytes || len(b.documents)+len(staged) >= b.opts.MaxDocuments || doc.size() > b.opts.MaxSourceBytes-total {
			return fmt.Errorf("%w: %s", ErrBuildBudget, raw.Path)
		}
		staged[raw.Path] = raw
		total += doc.size()
	}
	// A regular source only needs its ancestors checked. Link entries also
	// check descendants. This keeps ordinary one-at-a-time admission linear in
	// path depth rather than copying and sorting the growing snapshot each time.
	for p, f := range staged {
		for parent := path.Dir(p); ; parent = path.Dir(parent) {
			if b.documents[parent].Gitlink != "" || staged[parent].Gitlink != "" || b.documents[parent].Symlink != "" || staged[parent].Symlink != "" {
				return fmt.Errorf("document %s is inside link entry %s", p, parent)
			}
			if parent == "." {
				break
			}
		}
		if f.Gitlink == "" && f.Symlink == "" {
			continue
		}
		for name := range b.documents {
			if strings.HasPrefix(name, p+"/") {
				return fmt.Errorf("link %s contains document %s", p, name)
			}
		}
		for name := range staged {
			if strings.HasPrefix(name, p+"/") {
				return fmt.Errorf("link %s contains document %s", p, name)
			}
		}
	}
	for p, f := range staged {
		b.documents[p] = f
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

// AddFailure retains a document-local extraction gap without inventing facts.
// The caller must not pass context cancellation as a local parse failure.
func (b *Builder) AddFailure(doc Document, failure error) error {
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
	if _, ok := b.documents[doc.Path]; ok {
		return fmt.Errorf("facts already admitted for %s", doc.Path)
	}
	if !b.allowed(doc.Path) {
		return fmt.Errorf("document %s is outside allowed scope", doc.Path)
	}
	if doc.size() > b.opts.MaxDocumentBytes {
		return fmt.Errorf("%w: %s", ErrBuildBudget, doc.Path)
	}
	b.failures[doc.Path] = Diagnostic{Code: "parse_error", Message: failure.Error(), Subject: DocumentSubject, Location: emission.Location(frontend.DocumentOnly(doc.Path, doc.Content).SourceFile(), ir.Span{End: len(doc.Content)})}
	return nil
}

// Build runs Organize, Bind and Resolve using only admitted facts. A caller can
// keep older results while adding more facts and publishing another result.
func (b *Builder) Build(ctx context.Context) (*Graph, BuildReport, error) {
	b.buildMu.Lock()
	defer b.buildMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, b.Report(), err
	}
	result, err := b.assemble(ctx, b.documents, b.failures)
	if err != nil {
		return nil, b.Report(), err
	}
	if err := ctx.Err(); err != nil {
		return nil, b.Report(), err
	}
	b.mu.Lock()
	b.result = result
	b.mu.Unlock()
	return result, result.Report(), nil
}

// Result is the last successful publication (initially an empty graph).
func (b *Builder) Result() *Graph { b.mu.RLock(); defer b.mu.RUnlock(); return b.result }

func (b *Builder) Report() BuildReport { return b.Result().Report() }

// Options bounds a graph's build and query work. Zero values select finite defaults.
// Scope contains snapshot-relative, slash-separated document paths or directory prefixes.
// Empty Scope allows any relative path; documents are only analyzed when supplied.
type Options struct {
	// Level selects the analysis depth. An empty value selects O2.
	Level AnalysisLevel
	// Admission optionally selects parsed material and the published graph.
	// Nil preserves all supplied material and nodes produced by the chosen level.
	Admission *AdmissionPolicy
	// TagRules classifies Document and Directory paths without controlling parsing.
	// Nil selects BuiltinTagRules; an explicit empty slice disables all tags.
	TagRules []TagRule
	// TagLookup supplies stable snapshot path facts during admission and publication.
	TagLookup         TagLookup
	ResolutionContext ResolutionContext
	// ResourceReferences supplies explicit API semantics; nil enables none.
	ResourceReferences []ResourceReferenceRule
	// ExtractionCache optionally shares raw facts across snapshots; graph budgets
	// and relationship binding still apply independently to each Graph.
	ExtractionCache *ExtractionCache
	// BuildConcurrency bounds parallel document extraction within a batch.
	// Zero selects min(GOMAXPROCS, 4); one extracts serially.
	BuildConcurrency int
	// ModulePath supplies the root Go module identity for package organization
	// and import resolution. More specific ResolutionContext.GoModules win;
	// supplied go.mod declarations override same-root hints with diagnostics.
	ModulePath string
	Scope      []string
	// MaxNodes / MaxRelations / MaxEvidence bound publication. MaxEvidence also
	// caps the resolution context, including external declaration summaries.
	MaxDocuments, MaxNodes, MaxRelations int
	MaxEvidence                          int
	// Analysis independently bounds internal work before publication (since v0.16).
	Analysis                         AnalysisLimits
	MaxDocumentBytes, MaxSourceBytes int64
	ParseTimeout, QueryTimeout       time.Duration
	MaxQueryHops, MaxResultRows      int
	MaxResultBytes                   int64
}

func defaults(o *Options) error {
	switch o.Level {
	case "":
		o.Level = O2
	case O0, O1, O2:
	default:
		return fmt.Errorf("unknown analysis level %q (want O0, O1 or O2)", o.Level)
	}
	if err := o.Analysis.defaults(); err != nil {
		return err
	}
	for _, pair := range []struct {
		v   *int
		def int
	}{{&o.BuildConcurrency, min(runtime.GOMAXPROCS(0), 4)}, {&o.MaxDocuments, 256}, {&o.MaxNodes, 50000}, {&o.MaxRelations, 100000}, {&o.MaxEvidence, 1000000}, {&o.MaxQueryHops, 8}, {&o.MaxResultRows, 1000}} {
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

// ResolutionContext supplies snapshot-specific repository knowledge. It never
// loads files: only supplied Facts can become graph endpoints. Omitted imports
// use language defaults; an explicit empty Targets list means known unresolved.
type ResolutionContext struct {
	// TypeScriptProject supplies a virtual library to the built-in checker.
	// TypeScriptDeclarations, when present, supplies the binder's public names.
	TypeScriptProject *TypeScriptProject
	// TypeScriptProvider overrides the default in-memory TS/TSX checker.
	// A custom provider owns its inputs and cannot be combined with TypeScriptProject.
	TypeScriptProvider pkg.ReceiverProvider `json:"-"`
	// TypeScriptDeclarations supplies opt-in external evidence for TS and TSX.
	TypeScriptDeclarations *TypeScriptDeclarations
	// GoModules maps snapshot-relative module roots to module import paths.
	GoModules map[string]string
	// Imports supplies lexical module targets for Python and JavaScript/TypeScript.
	Imports []ImportResolution
}

// ImportResolution identifies a lexical import occurrence and supplies its
// candidate module documents. Targets exclude merely incidental dependencies
// (for example Python ancestor initializers). Confidence caps every derived
// binding; it is required even when no target exists.
type ImportResolution struct {
	Document   string
	Import     FactImport
	Targets    []string
	Confidence Confidence
	Basis      string
}

func compileResolution(context ResolutionContext, limit int) (ir.ResolutionContext, error) {
	out := ir.ResolutionContext{GoModules: map[string]string{}, Imports: map[ir.ImportKey]ir.ImportResolution{}}
	out.TypeScriptProvider = context.TypeScriptProvider
	used := len(context.GoModules)
	for root, module := range context.GoModules {
		if !fs.ValidPath(root) || strings.TrimSpace(module) == "" {
			return out, fmt.Errorf("invalid Go module mapping %q", root)
		}
		out.GoModules[root] = module
	}
	for _, entry := range context.Imports {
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
		out.Imports[key] = ir.ImportResolution{Targets: targets, Confidence: ir.Confidence(entry.Confidence), Basis: entry.Basis}
	}
	if used > limit {
		return out, fmt.Errorf("%w: resolution context", ErrBuildBudget)
	}
	var err error
	if project := context.TypeScriptProject; project != nil {
		if context.TypeScriptProvider != nil {
			return out, fmt.Errorf("TypeScriptProject cannot be combined with TypeScriptProvider")
		}
		if d := context.TypeScriptDeclarations; d != nil && d.Root != "" && d.Root != "." {
			return out, fmt.Errorf("TypeScriptProject requires a project-wide declaration scope")
		}
		var cost int
		out.TypeScriptProject, cost, err = ecmascript.CopyProject(project, limit-used)
		if err != nil {
			return out, err
		}
		used += cost
	}
	out.TypeScriptDeclarations, err = ecmascript.CopyDeclarations(context.TypeScriptDeclarations, limit-used)
	return out, err
}

// SetResolutionContext replaces repository knowledge before the next Build.
// It copies all input collections; previously published graphs remain unchanged.
func (b *Builder) SetResolutionContext(context ResolutionContext) error {
	resolution, err := compileResolution(context, b.opts.MaxEvidence)
	if err != nil {
		return err
	}
	b.buildMu.Lock()
	defer b.buildMu.Unlock()
	b.resolution = resolution
	return nil
}

func (g *Builder) allowed(p string) bool {
	for _, s := range g.opts.Scope {
		if s == "." || p == s || strings.HasPrefix(p, s+"/") {
			return true
		}
	}
	return len(g.opts.Scope) == 0
}

func (g *Builder) allowedDir(p string) bool { return g.allowed(p) }

func sortedFiles(files map[string]ir.Facts) []string {
	out := make([]string, 0, len(files))
	for p := range files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
