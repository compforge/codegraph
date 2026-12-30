package codegraph

import (
	"github.com/compforge/codegraph/internal/engine"
)

// Document is one source unit, symlink, or opaque gitlink supplied for graph construction.
// It may come from
// a filesystem, a Git revision, or memory; it need not exist on disk.
// Path is a slash-separated, snapshot-relative logical path (fs.ValidPath).
// It supplies identity, language detection, relative-import context, and source
// locations. Content is the complete source at that path, with offsets from zero;
// a gitlink instead supplies its pinned commit and has no source locations.
// Snapshot identity belongs to Graph. Each input is represented by a DocumentNodeKind
// node whose ID matches this document.
type Document = engine.Document

// Identifiable has a stable identity within one Graph snapshot.
type Identifiable = engine.Identifiable

// MaterialKey identifies the exact input to single-document extraction.
// Path participates in language detection and source locations. Digest
// covers the material kind and payload, independently of the path.
type MaterialKey = engine.MaterialKey

// Capabilities reports only implemented SDK and manifest adapters.
func Capabilities(languages ...string) []Capability {
	return engine.Capabilities(languages...)
}

// Languages lists the supported source and manifest adapters.
func Languages() []string {
	return engine.Languages()
}

// Language returns the selected adapter, or an empty string for other documents.
func Language(name string) string {
	return engine.Language(name)
}

type Capability = engine.Capability

// ExtractionOptions controls parser work independently of any graph snapshot.
// Cache is optional and caller-owned; a Facts value remains usable after eviction.
type ExtractionOptions = engine.ExtractionOptions

// Extractor owns bounded parsing. It has no graph, binding or snapshot state.
// Extract and Submit may be called concurrently. No worker survives its task.
type Extractor = engine.Extractor

func NewExtractor(opts ExtractionOptions) (*Extractor, error) {
	return engine.NewExtractor(opts)
}

// ExtractionCache reuses detached single-document facts across Graphs. It never
// retains bound relationships or graph state. The caller owns its lifetime.
// It is safe for concurrent
// Graphs, but concurrent misses may extract independently.
// Capacity bounds retained document versions and their source bytes, not total
// heap usage. A full cache skips new entries without changing build behavior.
type ExtractionCache = engine.ExtractionCache

// NewExtractionCache creates a bounded, in-memory extraction cache. Zero limits
// select 256 document versions and 32 MiB of source; negative limits are invalid.
func NewExtractionCache(maxDocuments int, maxSourceBytes int64) (*ExtractionCache, error) {
	return engine.NewExtractionCache(maxDocuments, maxSourceBytes)
}

// ImportResolver provides configuration-derived import targets for callers
// selecting a bounded workset before Analyze. Analyze applies these rules directly
// to its admitted facts. Ordinary relative imports still use language defaults.
type ImportResolver = engine.ImportResolver

// NewImportResolver indexes candidate paths and detached configuration facts
// from one snapshot. No candidate source is loaded. Supply package.json and
// tsconfig.json facts for JavaScript and TypeScript package and output paths.
func NewImportResolver(paths []string, configs ...Facts) (*ImportResolver, error) {
	return engine.NewImportResolver(paths, configs...)
}
