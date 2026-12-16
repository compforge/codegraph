package module

import (
	"github.com/compforge/codegraph/internal/analysis"
)

type Policy interface {
	ImportPaths(analysis.Facts, analysis.Import, map[string]analysis.Facts) []string
	Compatible(string) bool
	ImportConfidence(analysis.Import, int) analysis.Confidence
	ExportName(analysis.Facts, string) (string, bool)
	NestedImport(analysis.Import) bool
}

// ResolveImports supplements the isolated build context before external-use
// classification. Explicit caller entries, including empty targets, win.
// +link=component://docs/build.md
func ResolveImports(f analysis.Facts, resolution analysis.ResolutionContext, resolve func(string, string) (analysis.ImportResolution, bool)) {
	for _, imp := range f.Imports {
		if _, supplied := resolution.Import(f, imp); supplied || imp.Dynamic {
			continue
		}
		if match, ok := resolve(f.Path, imp.Path); ok {
			resolution.Imports[imp.Key(f.Path)] = match
		}
	}
}

type NamespaceIndex struct {
	*analysis.Index
	policy Policy
}

func (x *NamespaceIndex) ModulePaths(f analysis.Facts, imp analysis.Import) []string {
	var out []string
	for _, p := range x.ImportPaths(f, imp) {
		if target, ok := x.Files[p]; ok && x.policy.Compatible(target.Language) {
			out = append(out, p)
		}
	}
	return out
}
func (x *NamespaceIndex) ScopeFiles(f analysis.Facts) []string { return []string{f.Path} }

func (x *NamespaceIndex) ImportPaths(f analysis.Facts, imp analysis.Import) []string {
	if imp.Dynamic {
		return nil
	}
	if resolved, ok := x.Resolution.Import(f, imp); ok {
		return resolved.Targets
	}
	return x.policy.ImportPaths(f, imp, x.Files)
}
func (x *NamespaceIndex) ImportConfidence(f analysis.Facts, imp analysis.Import, count int) analysis.Confidence {
	resolved, ok := x.Resolution.Import(f, imp)
	if ok {
		count = max(count, len(resolved.Targets))
	}
	confidence := x.policy.ImportConfidence(imp, count)
	if ok {
		confidence = confidence.Weaker(resolved.Confidence)
	}
	return confidence
}
func (x *NamespaceIndex) ImportBasis(f analysis.Facts, imp analysis.Import) string {
	if resolved, ok := x.Resolution.Import(f, imp); ok && resolved.Basis != "" {
		return resolved.Basis
	}
	return "source_module"
}
