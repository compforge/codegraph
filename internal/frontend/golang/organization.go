package golang

import (
	"context"
	"go/token"
	"go/types"
	"path"
	"slices"
	"sort"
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

func (Adapter) Organize(ctx context.Context, scope ir.AnalysisScope) (ir.Organization, error) {
	units := map[ir.NamespaceKey]ir.Entity{}
	roots := map[string]ir.Ref{}
	var edges []Edge
	for _, p := range scope.Names {
		if err := ctx.Err(); err != nil {
			return ir.Organization{}, err
		}
		f := scope.Files[p]
		if f.Package == "" {
			continue
		}
		anchor := path.Dir(p)
		key := ir.NamespaceKey{Language: f.Language, Kind: "Package", Anchor: anchor, Name: f.Package}
		u, ok := units[key]
		if !ok {
			u = key.Entity(scope.Resolution.GoPackage(anchor, f.Package))
			units[key] = u
		}
		if root, module, ok := scope.Resolution.GoModule(anchor); ok {
			mk := moduleKey(root, module)
			owner, found := units[mk]
			if !found {
				owner = mk.Entity(module)
				units[mk] = owner
			}
			// A manifest declaration supplies ownership evidence when present;
			// caller context remains usable for deliberately partial source graphs.
			edge := Edge{Source: owner.Ref, Target: u.Ref, Kind: "contains", Confidence: "exact", Basis: "module_context", Path: p, Span: f.PackageSpan}
			if manifest := scope.Files[path.Join(root, "go.mod")]; manifest.Manifest != nil && manifest.Manifest.Name == module {
				edge.Basis = "source_manifest"
				edge.Evidence = []ir.Evidence{{Basis: "source_manifest", Confidence: "exact", Location: &ir.SourceLocation{Path: manifest.Path, Span: manifest.Manifest.NameSpan}}}
			}
			edges = append(edges, edge)
		}
		roots[p] = u.Ref
		edges = append(edges, Edge{Source: ir.DocumentRef(p), Target: u.Ref, Kind: "declares", Confidence: "exact", Basis: "source_namespace", Path: p, Span: f.PackageSpan})
	}
	out := make([]ir.Entity, 0, len(units))
	for _, unit := range units {
		out = append(out, unit)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref.SyntheticKey() < out[j].Ref.SyntheticKey() })
	return ir.Organization{Entities: out, Roots: roots, Edges: edges}, nil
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
			if x.Entities[target].Kind != "Package" {
				continue
			}
			alias := imp.Alias
			if alias == "" {
				alias = x.Entities[target].Name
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
					if target.IsDeclaration() && index.Entities[target].IsType() && (!strings.HasSuffix(target.Path, "_test.go") || strings.HasSuffix(name, "_test.go")) {
						targets = append(targets, target)
					}
				}
			}
			confidence := ir.Exact
			if len(targets) == 0 {
				g.Gaps = append(g.Gaps, Gap{Path: name, Code: "unresolved_receiver", Reference: d.Receiver, Relation: "contains", Span: d.Span})
			} else if len(targets) > 1 {
				confidence = ir.Constrained
			}
			for _, owner := range targets {
				index.Add(Edge{Source: owner, Target: ir.SourceRef(name, i), Kind: "contains", Confidence: confidence, Basis: "receiver_declaration", Path: name, Span: d.Span})
				if err := index.Err(); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
