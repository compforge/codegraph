package golang

import (
	"context"
	"encoding/json"
	"go/token"
	"go/types"
	"path"
	"sort"
	"strings"

	"github.com/compforge/codegraph/internal/compiler/ir"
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
	*ir.Index
	names  map[ir.SourceLocation]ir.NameBinding
	byFile map[string]map[string][]string
}

func (Adapter) Organize(ctx context.Context, scope ir.BuildScope) (ir.Organization, error) {
	units := map[string]ir.Entity{}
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
		qualified := scope.Resolution.GoPackage(anchor, f.Package)
		data, _ := json.Marshal([]string{f.Language, "Package", anchor, f.Package})
		key := string(data)
		u := units[key]
		if u.Kind == "" {
			u = ir.Entity{Ref: ir.SyntheticRef(key), Kind: "Package", Name: f.Package, QualifiedName: qualified, Language: f.Language}
		}
		if root, module, ok := scope.Resolution.GoModule(anchor); ok {
			owner := moduleEntity(root, module)
			moduleKey := owner.Ref.SyntheticKey()
			units[moduleKey] = owner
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
		units[key] = u
		edges = append(edges, Edge{Source: ir.DocumentRef(p), Target: ir.SyntheticRef(key), Kind: "declares", Confidence: "exact", Basis: "source_namespace", Path: p, Span: f.PackageSpan})
	}
	keys := make([]string, 0, len(units))
	for k := range units {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ir.Entity, 0, len(keys))
	for _, k := range keys {
		out = append(out, units[k])
	}
	return ir.Organization{Entities: out, Roots: roots, Edges: edges}, nil
}
func (x *NamespaceIndex) ScopeFiles(f ir.Facts) []string {
	root, ok := x.Roots[f.Path]
	if !ok {
		return []string{f.Path}
	}
	var out []string
	for _, contribution := range x.Namespace(root).Contributions() {
		p := contribution.Path
		if f.Language != "go" || !strings.HasSuffix(p, "_test.go") || strings.HasSuffix(f.Path, "_test.go") {
			out = append(out, p)
		}
	}
	return out
}

// +spec=Only the imports pass resolves directories. Later passes follow bound package identities.
// +link=component://docs/compiler/README.md
func (x *NamespaceIndex) importedFiles(f ir.Facts) map[string][]string {
	if imports, ok := x.byFile[f.Path]; ok {
		return imports
	}
	if x.byFile == nil {
		x.byFile = make(map[string]map[string][]string)
	}
	imports := map[string][]string{}
	x.byFile[f.Path] = imports
	for i, imp := range f.Imports {
		for _, target := range x.ImportTargets(ir.ImportItemRef(f.Path, i, -1)) {
			if x.Entities[target].Kind != "Package" {
				continue
			}
			alias := imp.Alias
			if alias == "" {
				alias = x.Entities[target].Name
			}
			for _, e := range x.Namespace(target).Contributions() {
				if !strings.HasSuffix(e.Path, "_test.go") {
					imports[alias] = append(imports[alias], e.Path)
				}
			}
		}
	}
	return imports
}

func (c *checker) bindReceivers(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
	c.ctx, c.index = ctx, g.Index
	index := g.Index
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.check(packageView{root: index.Roots[path], tests: strings.HasSuffix(path, "_test.go")})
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
