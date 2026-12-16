package codegraph

import (
	"fmt"
	"io/fs"

	"github.com/compforge/codegraph/internal/language/adapters/ecmascript"
)

// ImportResolver provides configuration-derived import targets for callers
// selecting a bounded workset before Build. Build applies these rules directly
// to its admitted facts. Ordinary relative imports still use language defaults.
type ImportResolver struct {
	js ecmascript.ModuleResolver
}

// NewImportResolver indexes candidate paths and detached configuration facts
// from one snapshot. No candidate source is loaded. Supply package.json and
// tsconfig.json facts for JavaScript and TypeScript package and output paths.
func NewImportResolver(paths []string, configs ...Facts) (*ImportResolver, error) {
	files := make(map[string]bool, len(paths))
	for _, p := range paths {
		if !fs.ValidPath(p) {
			return nil, fmt.Errorf("invalid import candidate %q", p)
		}
		files[p] = true
	}
	js := ecmascript.NewModuleResolver(func(p string) (string, bool) {
		if !files[p] {
			return "", false
		}
		return Language(p), true
	})
	seen := map[string]bool{}
	for _, f := range configs {
		if f.raw == nil {
			return nil, fmt.Errorf("configuration facts must be produced by an Extractor")
		}
		raw := f.raw
		if seen[raw.Path] {
			return nil, fmt.Errorf("duplicate import configuration %q", raw.Path)
		}
		seen[raw.Path] = true
		js.AddImportConfig(*raw)
	}
	return &ImportResolver{js: js}, nil
}

// Resolve returns a proposed input for ResolutionContext.Imports. False
// leaves the occurrence to existing language rules or caller evidence.
// A proposed target only participates in binding once admitted to the graph.
func (r *ImportResolver) Resolve(document string, imp FactImport) (ImportResolution, bool) {
	if imp.Dynamic || !fs.ValidPath(document) || !(ecmascript.Adapter{}).Compatible(Language(document)) {
		return ImportResolution{}, false
	}
	match, ok := r.js.Resolve(document, imp.Path)
	if !ok {
		return ImportResolution{}, false
	}
	return ImportResolution{Document: document, Import: imp, Targets: match.Targets, Confidence: Confidence(match.Confidence), Basis: match.Basis}, true
}
