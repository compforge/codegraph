package python

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (Adapter) Organize(ctx context.Context, scope ir.AnalysisScope) (ir.Organization, error) {
	files := scope.Files
	units := make([]ir.Entity, len(scope.Names))
	roots := map[string]ir.Ref{}
	var edges []ir.Edge
	names := scope.Names
	pythonPackages := map[string][]ir.Ref{}
	for i, p := range names {
		if err := ctx.Err(); err != nil {
			return ir.Organization{}, err
		}
		f := files[p]
		name := strings.TrimSuffix(path.Base(p), path.Ext(p))
		key := ir.NamespaceKey{Language: f.Language, Kind: pkg.Module, Anchor: p, Name: name}
		if name == "__init__" {
			dir := path.Dir(p)
			key.Kind, key.Name, key.Anchor = pkg.Package, path.Base(dir), dir+"/"+path.Ext(p)
		}
		unit := key.Entity(key.Name)
		units[i] = unit
		roots[p] = unit.Ref
		edges = append(edges, ir.Edge{Source: ir.DocumentRef(p), Target: unit.Ref, Kind: "declares", Confidence: ir.Exact, Basis: "source_namespace", Path: p, Span: ir.Span{End: len(f.Source)}})
		if f.Language == "python" && key.Kind == pkg.Package {
			dir := path.Dir(p)
			pythonPackages[dir] = append(pythonPackages[dir], unit.Ref)
		}
	}
	// Python parenthood follows loaded package initializers, not arbitrary folder
	// nesting. .py/.pyi remain separate source candidates until a typing policy exists.
	for i, p := range names {
		if err := ctx.Err(); err != nil {
			return ir.Organization{}, err
		}
		f := files[p]
		unit := &units[i]
		if f.Language != "python" {
			continue
		}
		dir := path.Dir(p)
		if unit.Kind == pkg.Package {
			if dir == "." {
				continue
			}
			dir = path.Dir(dir)
		}
		parents := pythonPackages[dir]
		for _, parent := range parents {
			confidence := ir.Exact
			if len(parents) > 1 {
				confidence = ir.Constrained
			}
			edges = append(edges, ir.Edge{Source: parent, Target: unit.Ref, Kind: "contains", Confidence: confidence, Basis: "package_child", Path: p, Span: ir.Span{End: len(f.Source)}})
		}
		// QualifiedName is display context, not identity. Loading a parent may enrich
		// it while the module ID and all existing declaration IDs remain stable.
		parts := []string{unit.Name}
		for dir != "." && len(pythonPackages[dir]) > 0 {
			parts = append([]string{path.Base(dir)}, parts...)
			dir = path.Dir(dir)
		}
		unit.QualifiedName = strings.Join(parts, ".")
	}
	return ir.Organization{Roots: roots, Edges: edges, Entities: units}, nil
}
