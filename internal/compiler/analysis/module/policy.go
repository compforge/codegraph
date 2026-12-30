// Package module binds imports, exports and names using the language policy
// supplied for each compilation unit.
package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

type Policy interface {
	ImportPaths(ir.Facts, ir.Import, ir.ModuleLookup) []string
	Compatible(string) bool
	ImportConfidence(ir.Import, int) ir.Confidence
	NestedImport(ir.Import) bool
}

// ResolveImports supplements the isolated build context before external-use
// classification. Explicit caller entries, including empty targets, win.
// +link=component://docs/compiler/README.md
func ResolveImports(f ir.Facts, resolution ir.ResolutionContext, resolve func(string, string) (ir.ImportResolution, bool)) {
	for _, imp := range f.Imports {
		if imp.Form == ir.FormDynamic {
			continue
		}
		explicit, supplied := resolution.Import(f, imp)
		if supplied && (explicit.Confidence != ir.Exact || len(explicit.Targets) != 1) {
			continue
		}
		match, ok := resolve(f.Path, imp.Path)
		if !ok {
			continue
		}
		if supplied {
			// A per-use decision can reuse an independently proven project
			// mapping, but never export its own override to other files.
			if !match.ProjectWide || len(match.Targets) != 1 || explicit.Targets[0] != match.Targets[0] {
				continue
			}
			explicit.ProjectWide = true
			match = explicit
		}
		resolution.Imports[imp.Key(f.Path)] = match
	}
}

type NamespaceIndex struct {
	*ir.Index
	policy Policy
}

// +spec=Resolve paths before following re-exports, including chains across JS, TS and TSX.
// +link=component://docs/compiler/README.md
func (r Rules) ModuleTargets(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	x := g.Index
	lookup := ir.AdmittedModules(x.Files)
	if x.Modules == nil {
		x.Modules = make(map[ir.ImportKey]ir.ModuleMatch)
	}
	for _, path := range paths {
		f := x.Files[path]
		for i, imp := range f.Imports {
			if err := ctx.Err(); err != nil {
				return err
			}
			if imp.Form == ir.FormDynamic || x.Resolution.ExternalImport(f.Path, i) {
				continue
			}
			key := imp.Key(path)
			resolved, supplied := x.Resolution.Import(f, imp)
			candidates := resolved.Targets
			if !supplied {
				candidates = r.Policy.ImportPaths(f, imp, lookup)
			}
			match := ir.ModuleMatch{Gitlinks: x.GitlinkPaths(candidates)}
			limit -= len(match.Gitlinks)
			if limit < 0 {
				return ir.ErrEvidenceLimit
			}
			for _, p := range candidates {
				if target, ok := x.Files[p]; ok && r.Policy.Compatible(target.Language) {
					if limit == 0 {
						return ir.ErrEvidenceLimit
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

func (x *NamespaceIndex) ModulePaths(f ir.Facts, imp ir.Import) []string {
	return x.Modules[imp.Key(f.Path)].Documents
}

func (x *NamespaceIndex) ImportConfidence(f ir.Facts, imp ir.Import, count int) ir.Confidence {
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
func (x *NamespaceIndex) ImportBasis(f ir.Facts, imp ir.Import) string {
	if resolved, ok := x.Resolution.Import(f, imp); ok && resolved.Basis != "" {
		return resolved.Basis
	}
	return "source_module"
}
