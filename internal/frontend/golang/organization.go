package golang

import (
	"context"
	"go/token"
	"go/types"
	"path"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

func ImportDir(module, imp string) (string, bool) {
	if module == "" {
		return "", false
	}
	if imp == module {
		return ".", true
	}
	if strings.HasPrefix(imp, module+"/") {
		return strings.TrimPrefix(imp, module+"/"), true
	}
	return "", false
}

func exported(name string) bool {
	return token.IsExported(name)
}

type NamespaceIndex struct {
	*packageIndex
	names map[ir.SourceLocation]ir.NameBinding
}

// A package can be qualified by a caller hint or by a newly admitted
// go.mod. Neither the module owner nor the import path defines its identity.
func Organize(ctx context.Context, x *ir.Index, paths []string) error {
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		ref, ok := x.Roots[p]
		if !ok {
			continue
		}
		unit := x.Nodes[ref]
		qualified, module := x.Resolution.GoPackage(path.Dir(p), unit.Name)
		if unit.QualifiedName != qualified {
			unit.QualifiedName = qualified
			x.RegisterNode(unit)
		}
		if module.Kind == "" {
			continue
		}
		// A manifest already contributed the module. Hints supply a root
		// only for the current solve and have no source declaration.
		manifest := x.Files[path.Join(module.Anchor, "go.mod")]
		key := ir.EdgeKey{Target: ref, Kind: "contains", Path: p, Span: x.Files[p].Namespace.Span}
		proof := ir.Evidence{Confidence: ir.Exact, Basis: "module_context"}
		if manifest.Manifest != nil && manifest.Manifest.Name == module.Name {
			key.Source = x.Roots[manifest.Path]
			proof.Basis = "source_manifest"
			proof.Location = &ir.SourceLocation{Path: manifest.Path, Span: manifest.Manifest.NameSpan}
		} else {
			owner := module.Node(module.Name)
			if _, exists := x.Nodes[owner.Ref]; !exists {
				x.RegisterNode(owner)
			}
			key.Source = owner.Ref
		}
		x.AddEvidence(key, proof)
		if err := x.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (x *packageIndex) ScopeFiles(f ir.Facts) []string {
	root, ok := x.Roots[f.Path]
	if !ok {
		return []string{f.Path}
	}
	return slices.Collect(x.packageFiles(packageView{root: root, tests: strings.HasSuffix(f.Path, "_test.go")}))
}

// +spec=Only the imports pass resolves directories. Later passes follow bound package identities.
// +link=component://docs/compiler/README.md
func (x *packageIndex) importedFiles(f ir.Facts) map[string][]string {
	if imports, ok := x.byFile[f.Path]; ok {
		return imports
	}
	if x.byFile == nil {
		x.byFile = make(map[string]map[string][]string)
	}
	imports := map[string][]string{}
	x.byFile[f.Path] = imports
	for i, imp := range f.Imports {
		for _, id := range x.imports[ir.ImportItemRef(f.Path, i, -1)] {
			target := x.Edges[id].Target
			if x.Nodes[target].NodeKind != "Package" {
				continue
			}
			alias := imp.Alias
			if alias == "" {
				alias = x.Nodes[target].Name
			}
			for path := range x.packageFiles(packageView{root: target}) {
				imports[alias] = append(imports[alias], path)
			}
		}
	}
	return imports
}

func (c *checker) bindReceivers(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
	index := g.Index
	if err := c.init(ctx, index); err != nil {
		return err
	}
	loader := c.loader()
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		loader.check(packageView{root: index.Roots[path], tests: strings.HasSuffix(path, "_test.go")})
	}
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := index.Files[name]
		for i, d := range f.Declarations {
			if d.Receiver == "" {
				continue
			}
			var targets []Ref
			fn, _ := c.defs[ir.DeclarationRef(name, i)].(*types.Func)
			if fn != nil && fn.Signature().Recv() != nil && !c.ambiguousType(fn.Signature().Recv().Type()) {
				if owner := namedReceiver(fn.Signature().Recv().Type()); owner != nil && owner.Obj().Pkg() == fn.Pkg() {
					if ref := c.decls[owner.Obj().Pos()]; ref.IsDeclaration() {
						targets = []Ref{ref}
					}
				}
			} else {
				for _, target := range index.Namespace(index.Roots[name]).Members(d.Receiver) {
					if target.IsDeclaration() && index.Nodes[target].IsType() && (!strings.HasSuffix(target.Path, "_test.go") || strings.HasSuffix(name, "_test.go")) {
						targets = append(targets, target)
					}
				}
			}
			confidence := ir.Exact
			if len(targets) == 0 {
				g.RecordFindings(ir.Finding{Path: name, Code: "unresolved_receiver", Reference: d.Receiver, Relation: "contains", Span: d.Span})
			} else if len(targets) > 1 {
				confidence = ir.Constrained
			}
			for _, owner := range targets {
				index.AddEvidence(
					ir.EdgeKey{Source: owner, Target: ir.SourceRef(name, i), Kind: "contains", Path: name, Span: d.Span},
					ir.Evidence{Confidence: confidence, Basis: "receiver_declaration"},
				)
				if err := index.Err(); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
