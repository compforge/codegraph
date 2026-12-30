// Package module binds imports, exports and names using the language policy
// supplied for each compilation unit.
package module

import (
	"context"
	"path"
	"slices"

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
	matcher := moduleMatcher{policy: r.Policy, index: x, lookup: ir.AdmittedModules(x.Files), cache: g.Preparation.Incremental.Modules}
	if x.Modules == nil {
		x.Modules = make(map[ir.ImportKey]ir.ModuleMatch)
	}
	for _, name := range paths {
		f := x.Files[name]
		var entries []*ir.ModuleSolution
		for i, imp := range f.Imports {
			if err := ctx.Err(); err != nil {
				return err
			}
			if imp.Form == ir.FormDynamic || x.Resolution.ExternalImport(name, i) {
				continue
			}
			if cache := matcher.cache; cache != nil && entries == nil {
				entries = moduleEntries(cache, &f)
			}
			match, err := matcher.resolve(ctx, &f, i, entries, limit)
			if err != nil {
				return err
			}
			limit -= len(match.Documents) + len(match.Gitlinks)
			x.Modules[imp.Key(name)] = match
		}
	}
	return nil
}

type moduleMatcher struct {
	policy Policy
	index  *ir.Index
	lookup ir.ModuleLookup
	cache  *ir.ModuleCache
}

func moduleEntries(cache *ir.ModuleCache, f *ir.Facts) []*ir.ModuleSolution {
	if cache.ByFile == nil {
		cache.ByFile = make(map[string][]*ir.ModuleSolution)
	}
	if entries := cache.ByFile[f.Path]; entries != nil {
		return entries
	}
	entries := make([]*ir.ModuleSolution, len(f.Imports))
	cache.ByFile[f.Path] = entries
	return entries
}

// +spec=On an append-only workset admitted inputs cannot change. Recompute
// when the effective project mapping changes or a previously absent input arrives.
// +link=component://docs/resource.md#跨批次复用模块匹配
func reusable(s *ir.ModuleSolution, supplied bool, targets []string, files map[string]ir.Facts) bool {
	if s == nil || s.Supplied != supplied || !slices.Equal(s.Targets, targets) {
		return false
	}
	for _, name := range s.Missing {
		if _, ok := files[name]; ok {
			return false
		}
	}
	return true
}

func (m moduleMatcher) resolve(ctx context.Context, f *ir.Facts, ordinal int, entries []*ir.ModuleSolution, limit int) (ir.ModuleMatch, error) {
	imp := f.Imports[ordinal]
	resolved, supplied := m.index.Resolution.Import(*f, imp)
	var solution *ir.ModuleSolution
	probe := m.lookup
	if entries != nil {
		if prior := entries[ordinal]; reusable(prior, supplied, resolved.Targets, m.index.Files) {
			// A hit still consumes the current graph's evidence budget.
			if len(prior.Match.Documents)+len(prior.Match.Gitlinks) > limit {
				return ir.ModuleMatch{}, ir.ErrEvidenceLimit
			}
			return prior.Match, nil
		}
		solution = &ir.ModuleSolution{Targets: resolved.Targets, Supplied: supplied}
		probe = func(name string) ir.ModuleFile {
			file := m.lookup(name)
			if !file.Present && m.cache.MayAdmit(name) {
				solution.Missing = append(solution.Missing, name)
			}
			return file
		}
	}
	candidates := resolved.Targets
	if !supplied {
		candidates = m.policy.ImportPaths(*f, imp, probe)
	}
	match := ir.ModuleMatch{Gitlinks: m.index.GitlinkPaths(candidates)}
	limit -= len(match.Gitlinks)
	if limit < 0 {
		return ir.ModuleMatch{}, ir.ErrEvidenceLimit
	}
	for _, name := range candidates {
		if err := ctx.Err(); err != nil {
			return ir.ModuleMatch{}, err
		}
		if target := probe(name); target.Present && m.policy.Compatible(target.Language) {
			if len(match.Documents) == limit {
				return ir.ModuleMatch{}, ir.ErrEvidenceLimit
			}
			match.Documents = append(match.Documents, name)
		}
		// An opaque ancestor can satisfy the import without admitting the candidate.
		if solution != nil {
			for dir := path.Dir(name); dir != "." && dir != "/"; dir = path.Dir(dir) {
				probe(dir)
			}
		}
	}
	if solution != nil {
		// A policy probe and several candidates can depend on the same path.
		if len(solution.Missing) > 1 {
			slices.Sort(solution.Missing)
			solution.Missing = slices.Compact(solution.Missing)
		}
		solution.Match = match
		entries[ordinal] = solution
	}
	return match, nil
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
