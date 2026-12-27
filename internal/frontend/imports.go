package frontend

import (
	"fmt"
	"io/fs"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/internal/frontend/ecmascript"
)

// ImportResolver applies manifest-backed mappings before source admission.
// Only paths and detached configuration facts participate in this lookup.
type ImportResolver struct {
	js ecmascript.ModuleResolver
}

func NewImportResolver(paths []string) (ImportResolver, error) {
	files := make(map[string]bool, len(paths))
	for _, p := range paths {
		if !fs.ValidPath(p) {
			return ImportResolver{}, fmt.Errorf("invalid import candidate %q", p)
		}
		files[p] = true
	}
	js := ecmascript.NewModuleResolver(func(p string) (string, bool) {
		if !files[p] {
			return "", false
		}
		return Detect(p), true
	})
	return ImportResolver{js: js}, nil
}

func (r ImportResolver) AddConfig(f ir.Facts) {
	r.js.AddImportConfig(f)
}

func (r ImportResolver) Resolve(document, specifier string) (ir.ImportResolution, bool) {
	if !fs.ValidPath(document) || !(ecmascript.Adapter{}).Compatible(Detect(document)) {
		return ir.ImportResolution{}, false
	}
	return r.js.Resolve(document, specifier)
}
