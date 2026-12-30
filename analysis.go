package codegraph

import (
	"context"

	"github.com/compforge/codegraph/internal/engine"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Analyze creates a graph from one explicit source-document batch. Document
// selection and source loading belong to the caller; this entrypoint never
// discovers additional files implicitly.
func Analyze(ctx context.Context, snapshot string, documents []Document, opts Options) (*Graph, analysis.GraphReport, error) {
	return engine.Analyze(ctx, snapshot, documents, opts)
}

// DocumentSource reads a single immutable snapshot. A successful result
// must match the requested path. Returned bytes must stay immutable until the request returns.
type DocumentSource = engine.DocumentSource

// Session shares extraction facts across independent analyses of one snapshot.
// All requests reuse cache hits. The analysis.All goal only admits new entries
// when the caller supplies Options.ExtractionCache. Release waits for active work.
type Session = engine.Session

// NewSession indexes paths without reading source bytes. Options.Scope is
// a fixed upper bound. An analysis.Request may further restrict that scope.
func NewSession(snapshot analysis.Snapshot, source DocumentSource, opts Options) (*Session, error) {
	return engine.NewSession(snapshot, source, opts)
}

// Batch collects complete Facts for one source snapshot and publishes a new
// immutable Graph on each successful Analyze. Failed attempts leave Result intact.
// Snapshot-specific binding is never cached in Facts or Extractor.
type Batch = engine.Batch

// NewBatch collects material supplied explicitly by the caller.
func NewBatch(snapshot string, opts Options) (*Batch, error) {
	return engine.NewBatch(snapshot, opts)
}

// Options bounds a graph's build and query work. Zero values select finite defaults.
// Scope contains snapshot-relative, slash-separated document paths or directory prefixes.
// Empty Scope allows any relative path; documents are only analyzed when supplied.
type Options = engine.Options

// ImportResolution identifies a lexical import occurrence and supplies its
// candidate module documents. Targets exclude merely incidental dependencies
// (for example Python ancestor initializers). Confidence caps every derived
// binding; it is required even when no target exists.
type ImportResolution = engine.ImportResolution

// ResourcePolicy bounds a build independently of its analysis level.
// Zero values select finite defaults. Limits are ceilings, not reservations.
type ResourcePolicy = engine.ResourcePolicy

// AnalysisLimits bounds semantic work independently of the published graph.
// Zero values use finite defaults; Node/Relation budgets only charge publication.
type AnalysisLimits = engine.AnalysisLimits

// AdmissionPolicy separates material selection from graph publication. NodeKinds
// never restrict extraction or binding. Nil ParseTags and NodeKinds admit all;
// empty slices admit none. ExcludedTags apply to documents and ancestor directories.
// Recognized manifests still supply metadata when their tags are not selected for parsing.
type AdmissionPolicy = engine.AdmissionPolicy

// AnalysisAdmission returns a fresh policy for code understanding and impact
// consumers. Documents, directories and language namespaces remain as context.
// Git ignore evaluation belongs to the snapshot owner, not this library.
func AnalysisAdmission() *AdmissionPolicy {
	return engine.AnalysisAdmission()
}

// ResourceReferenceRule declares an API that forms a file URL from a relative
// path argument and the current module URL argument. This is supplied semantic
// knowledge, not an inference that a function reads or writes the file.
// Module empty matches an unshadowed global; otherwise it is an import specifier.
// Rules are opt-in, copied at construction, and never affect extraction caches.
type ResourceReferenceRule = engine.ResourceReferenceRule

type ExpansionPolicy = engine.ExpansionPolicy

const (
	SeedsOnly          = engine.SeedsOnly
	BetweenSeeds       = engine.BetweenSeeds
	DirectDependencies = engine.DirectDependencies
	DirectDependents   = engine.DirectDependents
)

// DocumentExpansion describes exploration within one snapshot. BetweenSeeds
// defaults to two hops. Direct policies allow one. Uses includes every direct semantic dependency.
// Empty SourceKinds accepts
// semantic dependencies and resolved file imports. Only continuous symbol
// paths can bridge seeds. Each candidate may be parsed during exploration.
type DocumentExpansion = engine.DocumentExpansion

// AnalyzeLocal builds from seeds plus evidence-backed additions. The caller owns
// candidate discovery and source access. Both phases obey Options independently.
func AnalyzeLocal(ctx context.Context, snapshot string, seeds []Document, expand DocumentExpansion, opts Options) (*Graph, analysis.LocalReport, error) {
	return engine.AnalyzeLocal(ctx, snapshot, seeds, expand, opts)
}
