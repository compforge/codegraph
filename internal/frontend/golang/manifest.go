package golang

import (
	"context"
	"path"

	"github.com/compforge/codegraph/internal/ir"
)

func moduleKey(root, name string) ir.NamespaceKey {
	return ir.NamespaceKey{Language: "go", Kind: "Module", Anchor: root, Name: name}
}

// CheckModules reports conflicts against the caller's original hints.
// +spec=A supplied go.mod declaration wins over conflicting caller hints, with a diagnostic.
func CheckModules(scope *ir.AnalysisScope, paths []string) []ir.Gap {
	var gaps []ir.Gap
	for _, p := range paths {
		f := scope.Files[p]
		if f.Manifest == nil || f.Manifest.Format != "gomod" || f.Manifest.Name == "" {
			continue
		}
		root, name := path.Dir(p), f.Manifest.Name
		if old := scope.Resolution.GoModuleHints[root]; old != "" && old != name {
			gaps = append(gaps, ir.Gap{Path: p, Span: f.Manifest.NameSpan, Code: "conflicting_module_context", Reference: "supplied go.mod overrides conflicting module context", Relation: "contains"})
		}
	}
	return gaps
}

// ModuleOrganizer contributes module identities even when no Go source is admitted.
type ModuleOrganizer struct{}

func (ModuleOrganizer) Organize(ctx context.Context, scope ir.AnalysisScope) (ir.Organization, error) {
	out := ir.Organization{Roots: map[string]ir.Ref{}}
	for _, p := range scope.Names {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		f := scope.Files[p]
		if f.Manifest == nil || f.Manifest.Format != "gomod" || f.Manifest.Name == "" {
			continue
		}
		owner := moduleKey(path.Dir(p), f.Manifest.Name).Node(f.Manifest.Name)
		out.Nodes = append(out.Nodes, owner)
		out.Roots[p] = owner.Ref
		out.Edges = append(out.Edges, ir.Edge{Edge: ir.DocumentRef(p).To(owner.Ref), RelationKind: "declares", Confidence: "exact", Basis: "source_manifest", Path: p, Span: f.Manifest.NameSpan})
	}
	return out, nil
}
