package golang

import (
	"context"
	"encoding/json"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/compforge/codegraph/internal/analysis"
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
	for _, r := range name {
		return unicode.IsUpper(r)
	}
	return false
}

type NamespaceIndex struct {
	*analysis.Index
	byFile map[string]map[string][]string
}

func (Adapter) Organize(ctx context.Context, scope analysis.BuildScope) (analysis.Organization, error) {
	units := map[string]analysis.Entity{}
	roots := map[string]analysis.Ref{}
	var edges []Edge
	for _, p := range scope.Names {
		if err := ctx.Err(); err != nil {
			return analysis.Organization{}, err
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
			u = analysis.Entity{Ref: analysis.SyntheticRef(key), Kind: "Package", Name: f.Package, QualifiedName: qualified, Language: f.Language}
		}
		if root, module, ok := scope.Resolution.GoModule(anchor); ok {
			owner := ModuleEntity(root, module)
			moduleKey := owner.Ref.SyntheticKey()
			units[moduleKey] = owner
			// A manifest declaration supplies ownership evidence when present;
			// caller context remains usable for deliberately partial source graphs.
			edge := Edge{Source: owner.Ref, Target: u.Ref, Kind: "contains", Confidence: "exact", Basis: "module_context", Path: p, Span: f.PackageSpan}
			if manifest := scope.Files[path.Join(root, "go.mod")]; manifest.Manifest != nil && manifest.Manifest.Name == module {
				edge.Basis = "source_manifest"
				edge.Evidence = []analysis.Evidence{{Basis: "source_manifest", Confidence: "exact", Location: &analysis.SourceLocation{Path: manifest.Path, Span: manifest.Manifest.NameSpan}}}
			}
			edges = append(edges, edge)
		}
		roots[p] = u.Ref
		units[key] = u
		edges = append(edges, Edge{Source: analysis.DocumentRef(p), Target: analysis.SyntheticRef(key), Kind: "declares", Confidence: "exact", Basis: "source_namespace", Path: p, Span: f.PackageSpan})
	}
	keys := make([]string, 0, len(units))
	for k := range units {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]analysis.Entity, 0, len(keys))
	for _, k := range keys {
		out = append(out, units[k])
	}
	return analysis.Organization{Entities: out, Roots: roots, Edges: edges}, nil
}
func (x *NamespaceIndex) ScopeFiles(f analysis.Facts) []string {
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
// +link=component://docs/build.md
func (x *NamespaceIndex) importedFiles(f analysis.Facts) map[string][]string {
	if imports, ok := x.byFile[f.Path]; ok {
		return imports
	}
	if x.byFile == nil {
		x.byFile = make(map[string]map[string][]string)
	}
	imports := map[string][]string{}
	x.byFile[f.Path] = imports
	for i, imp := range f.Imports {
		for _, target := range x.ImportTargets(analysis.ImportItemRef(f.Path, i, -1)) {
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
