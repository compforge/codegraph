package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

type Policy interface {
	ImportPaths(semantic.Facts, semantic.Import, map[string]semantic.Facts) []string
	Compatible(string) bool
	ImportConfidence(semantic.Import, int) semantic.Confidence
	ExportName(semantic.Facts, string) (string, bool)
	NestedImport(semantic.Import) bool
}

// ResolveImports supplements the isolated build context before external-use
// classification. Explicit caller entries, including empty targets, win.
// +link=component://docs/compiler.md
func ResolveImports(f semantic.Facts, resolution semantic.ResolutionContext, resolve func(string, string) (semantic.ImportResolution, bool)) {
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
	*semantic.Index
	policy Policy
}

// +spec=Resolve paths before following re-exports, including chains across JS, TS and TSX.
// +link=component://docs/compiler.md
func (r Rules) moduleTargets(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	x := g.Index
	if x.Modules == nil {
		x.Modules = make(map[semantic.ImportKey]semantic.ModuleMatch)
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
				candidates = r.Policy.ImportPaths(f, imp, x.Files)
			}
			match := semantic.ModuleMatch{Gitlinks: x.GitlinkPaths(candidates)}
			limit -= len(match.Gitlinks)
			if limit < 0 {
				return semantic.ErrEvidenceLimit
			}
			for _, p := range candidates {
				if target, ok := x.Files[p]; ok && r.Policy.Compatible(target.Language) {
					if limit == 0 {
						return semantic.ErrEvidenceLimit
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

func (x *NamespaceIndex) ModulePaths(f semantic.Facts, imp semantic.Import) []string {
	return x.Modules[imp.Key(f.Path)].Documents
}

func (x *NamespaceIndex) ImportConfidence(f semantic.Facts, imp semantic.Import, count int) semantic.Confidence {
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
func (x *NamespaceIndex) ImportBasis(f semantic.Facts, imp semantic.Import) string {
	if resolved, ok := x.Resolution.Import(f, imp); ok && resolved.Basis != "" {
		return resolved.Basis
	}
	return "source_module"
}
