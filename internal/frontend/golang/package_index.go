package golang

import (
	"iter"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

type packageView struct {
	root  Ref
	tests bool
}

// Package membership and imports are fixed before receiver binding. Cache
// only Go file visibility and alias resolution for this checker.
// +link=component://docs/frontend/go.md#声明与组织
type packageIndex struct {
	*ir.Graph
	byView map[packageView][]string
	byFile map[string]map[string][]string
}

func (x *packageIndex) Release() { *x = packageIndex{} }

// +spec=The SDK and fallback lookup borrow the same path-ordered files.
// Only tests in the package can see its test declarations.
// +link=component://docs/frontend/go.md#声明与组织
func (x *packageIndex) packageFiles(view packageView) []string {
	if paths, ok := x.byView[view]; ok {
		return paths
	}
	var paths []string
	for id := range x.Topology().Incoming(view.root) {
		e := &x.Edges[id]
		if e.RelationKind != pkg.Declares || !e.Source.IsDocument() || x.Roots[e.Path] != view.root || x.Files[e.Path].Language != "go" {
			continue
		}
		if view.tests || !strings.HasSuffix(e.Path, "_test.go") {
			paths = append(paths, e.Path)
		}
	}
	slices.Sort(paths)
	if x.byView == nil {
		x.byView = make(map[packageView][]string)
	}
	x.byView[view] = paths
	return paths
}

func (x *packageIndex) ScopeFiles(f ir.Facts) []string {
	root, ok := x.Roots[f.Path]
	if !ok {
		return []string{f.Path}
	}
	return x.packageFiles(packageView{root: root, tests: strings.HasSuffix(f.Path, "_test.go")})
}

// +spec=Follow imports from the source item only. Document imports and
// aliases are separate edges. Parallel sites still count independently.
// +link=component://docs/frontend/go.md#声明与组织
func (x *packageIndex) importTargets(path string, ordinal int) iter.Seq[Ref] {
	return func(yield func(Ref) bool) {
		for id := range x.Topology().Outgoing(ir.ImportItemRef(path, ordinal, -1)) {
			e := &x.Edges[id]
			if e.RelationKind == pkg.Imports && x.Files[e.Path].Language == "go" && !yield(e.Target) {
				return
			}
		}
	}
}

// go/types needs one unambiguous package. A gitlink is also an import
// target and must participate in the uniqueness check.
func (x *packageIndex) importedPackage(path string, ordinal int) (Ref, bool) {
	var root Ref
	found := false
	for target := range x.importTargets(path, ordinal) {
		if found || x.Nodes[target].NodeKind != pkg.Package {
			return Ref{}, false
		}
		root, found = target, true
	}
	return root, found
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
	for i, imp := range f.Imports {
		for target := range x.importTargets(f.Path, i) {
			if x.Nodes[target].NodeKind != pkg.Package {
				continue
			}
			alias := imp.Alias
			if alias == "" {
				alias = x.Nodes[target].Name
			}
			paths := x.packageFiles(packageView{root: target})
			if len(paths) > 0 {
				imports[alias] = append(imports[alias], paths...)
			}
		}
	}
	x.byFile[f.Path] = imports
	return imports
}
