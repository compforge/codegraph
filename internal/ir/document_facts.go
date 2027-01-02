package ir

import (
	"maps"

	"github.com/compforge/codegraph/pkg/resource"
)

// ForAnalysis selects the inputs of a private batch. The extraction cache
// can still serve exploration and other analysis levels from the original.
// +link=component://docs/ir/README.md#事实的生命周期
func (f Facts) ForAnalysis(plan AnalysisPlan) Facts {
	f.Statements = nil
	if plan.StructureOnly {
		f.releaseFlow()
		f.Predeclared = nil
	}
	return f
}

// Only detach references. Other copies can share every underlying table.
func (f *Facts) releaseFlow() {
	f.StructuredFlow = nil
	f.MemberReceivers = nil
	f.Values = nil
}

// workingFiles detaches the table at the first write. A source graph, a
// prepared adapter or another solve may still be reading the original.
// +spec=Only replace fields in a private Facts value. The underlying tables remain shared.
// +link=component://docs/ir/README.md#事实的生命周期
func (g *Graph) workingFiles() map[string]Facts {
	if g.Resolution.flows.files == nil {
		files := maps.Clone(g.Scope.Files)
		g.Scope.Files, g.Files = files, files
		g.Resolution.flows.files = files
	}
	return g.Files
}

// ReleaseStructuredFlow follows the final definition pass, including files
// solved on demand. Guard CFGs and return summaries have separate owners.
func (g *Graph) ReleaseStructuredFlow(paths []string) {
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.StructuredFlow != nil {
			f.StructuredFlow = nil
			g.workingFiles()[path] = f
		}
	}
}

// ReleaseLexical follows the final lookup of direct imports and qualifiers.
func (g *Graph) ReleaseLexical(path string) {
	f := g.Scope.Files[path]
	if f.Lexical != nil || f.localNames != nil {
		f.Lexical, f.localNames = nil, nil
		g.workingFiles()[path] = f
	}
}

// Reuse the solve's detached table, or project directly if no pass needed
// a private table before the checkpoint.
func (g *Graph) retainResolutionFiles() {
	files := g.Resolution.flows.files
	if files == nil {
		files = make(map[string]Facts, len(g.Scope.Files))
	}
	for path, f := range g.Scope.Files {
		out := Facts{
			Path: f.Path, Language: f.Language, Symlink: f.Symlink, Gitlink: f.Gitlink,
			Source: f.Source, LineStarts: f.LineStarts, Manifest: f.Manifest,
			Declarations: f.Declarations, DeclarationGroups: f.DeclarationGroups,
			Calls: f.Calls, References: f.References, TypeRelations: f.TypeRelations,
			ResourceReferences: f.ResourceReferences,
		}
		if !g.Plan.StructureOnly {
			out.Values = resolutionValues(f.Values)
		}
		files[path] = out
	}
	g.Scope.Files, g.Files = files, files
	if !g.Plan.StructureOnly {
		g.Resolution.flows = documentFlows{files: files}
	}
}

// documentFlows owns just the flow references in a private document table.
// Direct and resumed solves share this lifetime. Ordinals and evidence survive.
type documentFlows struct {
	files map[string]Facts
}

var _ resource.Resource = (*documentFlows)(nil)

func (flows *documentFlows) Release() {
	for path, f := range flows.files {
		if f.Values != nil || f.StructuredFlow != nil || f.MemberReceivers != nil {
			f.releaseFlow()
			flows.files[path] = f
		}
	}
	flows.files = nil
}
