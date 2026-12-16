package module

import (
	"context"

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

// +spec=Resolve paths before following re-exports, including chains across JS, TS and TSX.
// +link=component://docs/build.md
func (r rules) moduleTargets(ctx context.Context, g *analysis.SemanticGraph, paths []string, limit int) error {
	x := g.Index
	if x.Modules == nil {
		x.Modules = make(map[analysis.ImportKey]analysis.ModuleMatch)
	}
	for _, path := range paths {
		f := x.Files[path]
		for i, imp := range f.Imports {
			if err := ctx.Err(); err != nil {
				return err
			}
			if imp.Dynamic || f.External != nil && f.External.Import(i) {
				continue
			}
			key := imp.Key(path)
			resolved, supplied := x.Resolution.Import(f, imp)
			candidates := resolved.Targets
			if !supplied {
				candidates = r.policy.ImportPaths(f, imp, x.Files)
			}
			match := analysis.ModuleMatch{Gitlinks: x.GitlinkPaths(candidates)}
			limit -= len(match.Gitlinks)
			if limit < 0 {
				return analysis.ErrEvidenceLimit
			}
			for _, p := range candidates {
				if target, ok := x.Files[p]; ok && r.policy.Compatible(target.Language) {
					if limit == 0 {
						return analysis.ErrEvidenceLimit
					}
					limit--
					match.Documents = append(match.Documents, p)
				}
			}
			x.Modules[key] = match
		}
	}
	return nil
}

func (x *NamespaceIndex) ModulePaths(f analysis.Facts, imp analysis.Import) []string {
	return x.Modules[imp.Key(f.Path)].Documents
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
