package frontend

import (
	"fmt"
	"io/fs"

	"github.com/compforge/codegraph/internal/frontend/ecmascript"
	"github.com/compforge/codegraph/internal/ir"
)

// ImportResolver applies manifest-backed mappings before source admission.
// Only paths and detached configuration facts participate in this lookup.
type ImportResolver struct {
	sources *ir.Graph
	js      ecmascript.ModuleResolver
}

func NewImportResolver(paths []string) (ImportResolver, error) {
	files := make(map[string]bool, len(paths))
	for _, p := range paths {
		if !fs.ValidPath(p) {
			return ImportResolver{}, fmt.Errorf("invalid import candidate %q", p)
		}
		files[p] = true
	}
	sources := ir.NewSources(ir.AnalysisScope{})
	js := ecmascript.NewModuleResolver(&sources.Scope, func(p string) ir.ModuleFile {
		if !files[p] {
			return ir.ModuleFile{}
		}
		return ir.ModuleFile{Present: true, Language: Detect(p)}
	})
	return ImportResolver{sources: sources, js: js}, nil
}

func (r ImportResolver) AddConfig(f ir.Facts) {
	if f.ImportConfig != nil {
		r.sources.AddDocument(ir.Facts{Path: f.Path, ImportConfig: f.ImportConfig})
	}
}

func (r ImportResolver) Resolve(document, specifier string) (ir.ImportResolution, bool) {
	if !fs.ValidPath(document) || !(ecmascript.Adapter{}).Compatible(Detect(document)) {
		return ir.ImportResolution{}, false
	}
	return r.js.Resolve(document, specifier)
}
