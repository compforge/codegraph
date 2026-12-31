package python

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func namespace(f Facts) *ir.NamespaceDeclaration {
	name := strings.TrimSuffix(path.Base(f.Path), path.Ext(f.Path))
	key := ir.NamespaceKey{Language: f.Language, Kind: pkg.Module, Anchor: f.Path, Name: name}
	if name == "__init__" {
		dir := path.Dir(f.Path)
		key.Kind, key.Name, key.Anchor = pkg.Package, path.Base(dir), dir+"/"+path.Ext(f.Path)
	}
	return key.Declare(key.Name, ir.Span{End: len(f.Source)}, "source_namespace")
}

func Organize(ctx context.Context, x *ir.Index, paths []string) error {
	pythonPackages := map[string][]ir.Ref{}
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if root, ok := x.Roots[p]; ok && x.Nodes[root].NodeKind == pkg.Package {
			dir := path.Dir(p)
			pythonPackages[dir] = append(pythonPackages[dir], root)
		}
	}
	// Python parenthood follows loaded package initializers, not arbitrary folder
	// nesting. .py/.pyi remain separate source candidates until a typing policy exists.
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		root, ok := x.Roots[p]
		if !ok {
			continue
		}
		unit := x.Nodes[root]
		dir := path.Dir(p)
		if unit.NodeKind == pkg.Package {
			if dir == "." {
				continue
			}
			dir = path.Dir(dir)
		}
		parents := pythonPackages[dir]
		if len(parents) == 0 {
			continue
		}
		confidence := ir.Exact
		if len(parents) > 1 {
			confidence = ir.Constrained
		}
		for _, parent := range parents {
			x.AddEvidence(ir.EdgeKey{Source: parent, Target: unit.Ref, Kind: "contains", Path: p, Span: x.Files[p].Namespace.Span}, ir.Evidence{Confidence: confidence, Basis: "package_child"})
		}
		// QualifiedName is display context, not identity. Loading a parent may enrich
		// it while the module ID and all existing declaration IDs remain stable.
		parts := []string{unit.Name}
		for dir != "." && len(pythonPackages[dir]) > 0 {
			parts = append([]string{path.Base(dir)}, parts...)
			dir = path.Dir(dir)
		}
		unit.QualifiedName = strings.Join(parts, ".")
		x.RegisterNode(unit)
	}
	return x.Err()
}
