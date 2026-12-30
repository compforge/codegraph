package engine

import (
	"fmt"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/pkg"
)

// ImportResolver provides configuration-derived import targets for callers
// selecting a bounded workset before Analyze. Analyze applies these rules directly
// to its admitted facts. Ordinary relative imports still use language defaults.
type ImportResolver struct {
	resolver frontend.ImportResolver
}

// NewImportResolver indexes candidate paths and detached configuration facts
// from one snapshot. No candidate source is loaded. Supply package.json and
// tsconfig.json facts for JavaScript and TypeScript package and output paths.
func NewImportResolver(paths []string, configs ...Facts) (*ImportResolver, error) {
	resolver, err := frontend.NewImportResolver(paths)
	if err != nil {
		return nil, err
	}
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
		resolver.AddConfig(*raw)
	}
	return &ImportResolver{resolver: resolver}, nil
}

// Resolve returns a proposed input for Options.Imports. False
// leaves the occurrence to existing language rules or caller evidence.
// A proposed target only participates in binding once admitted to the graph.
func (r *ImportResolver) Resolve(document string, imp FactImport) (ImportResolution, bool) {
	if imp.Dynamic {
		return ImportResolution{}, false
	}
	match, ok := r.resolver.Resolve(document, imp.Path)
	if !ok {
		return ImportResolution{}, false
	}
	return ImportResolution{Document: document, Import: imp, Targets: match.Targets, Confidence: pkg.Confidence(match.Confidence), Basis: match.Basis}, true
}
