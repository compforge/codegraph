package golang

import (
	"context"
	"encoding/json"
	"path"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func moduleEntity(root, name string) ir.Entity {
	data, _ := json.Marshal([]string{"go", "Module", root, name})
	return ir.Entity{Ref: ir.SyntheticRef(string(data)), Kind: "Module", Name: name, QualifiedName: name, Language: "go"}
}

// ConfigureModules applies supplied source declarations before organization
// and binding. It copies context so another build or old Graph cannot be changed.
// +spec=`A supplied go.mod declaration wins over conflicting caller hints, with a diagnostic`
func ConfigureModules(scope *ir.BuildScope, paths []string) []ir.Gap {
	resolution := &scope.Resolution
	modules := make(map[string]string, len(resolution.GoModules))
	for root, name := range resolution.GoModules {
		modules[root] = name
	}
	var gaps []ir.Gap
	for _, p := range paths {
		f := scope.Files[p]
		if f.Manifest == nil || f.Manifest.Format != "gomod" || f.Manifest.Name == "" {
			continue
		}
		root, name := path.Dir(p), f.Manifest.Name
		if old := modules[root]; old != "" && old != name {
			gaps = append(gaps, ir.Gap{Path: p, Span: f.Manifest.NameSpan, Code: "conflicting_module_context", Reference: "supplied go.mod overrides conflicting module context", Relation: "contains"})
		}
		modules[root] = name
	}
	resolution.GoModules = modules
	return gaps
}

// ModuleOrganizer contributes module identities even when no Go source is admitted.
type ModuleOrganizer struct{}

func (ModuleOrganizer) Organize(ctx context.Context, scope ir.BuildScope) (ir.Organization, error) {
	out := ir.Organization{Roots: map[string]ir.Ref{}}
	for _, p := range scope.Names {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		f := scope.Files[p]
		if f.Manifest == nil || f.Manifest.Format != "gomod" || f.Manifest.Name == "" {
			continue
		}
		owner := moduleEntity(path.Dir(p), f.Manifest.Name)
		out.Entities = append(out.Entities, owner)
		out.Roots[p] = owner.Ref
		out.Edges = append(out.Edges, ir.Edge{Source: ir.DocumentRef(p), Target: owner.Ref, Kind: "declares", Confidence: "exact", Basis: "source_manifest", Path: p, Span: f.Manifest.NameSpan})
	}
	return out, nil
}
