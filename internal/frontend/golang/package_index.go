package golang

import (
	"context"
	"iter"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/resource"
)

// packageIndex borrows the semantic graph after Go import binding. Later
// passes can append unrelated edges without moving the original edge IDs.
// +link=component://docs/frontend/go.md#声明与组织
type packageIndex struct {
	*ir.Graph
	contributions map[Ref][]int
	imports       map[Ref][]int
	byFile        map[string]map[string][]string
}

var (
	_ resource.Analyzer = (*packageIndex)(nil)
	_ resource.Resource = (*packageIndex)(nil)
)

// +spec=Only declarations of package roots and imports from source items
// feed package lookup. Package files follow path order regardless of
// admission order. Parallel import sites retain their original edge IDs.
// +link=component://docs/frontend/go.md#声明与组织
func (x *packageIndex) Analyze(ctx context.Context) error {
	if err := ctx.Err(); err != nil || x.contributions != nil {
		return err
	}
	contributions := make(map[Ref][]int)
	imports := make(map[Ref][]int)
	for id := range x.Edges {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := &x.Edges[id]
		switch e.RelationKind {
		case pkg.Declares:
			if !e.Source.IsDocument() || x.Roots[e.Path] != e.Target || x.Files[e.Path].Language != "go" {
				continue
			}
			contributions[e.Target] = append(contributions[e.Target], id)
		case pkg.Imports:
			if e.Source.IsDocument() || x.Files[e.Path].Language != "go" {
				continue
			}
			imports[e.Source] = append(imports[e.Source], id)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, ids := range contributions {
		if err := ctx.Err(); err != nil {
			return err
		}
		slices.SortFunc(ids, func(a, b int) int { return strings.Compare(x.Edges[a].Path, x.Edges[b].Path) })
	}
	x.contributions, x.imports = contributions, imports
	return nil
}

func (x *packageIndex) Release() {
	x.contributions, x.imports, x.byFile = nil, nil, nil
}

// The checker and fallback lookup must see the same package files.
func (x *packageIndex) packageFiles(view packageView) iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, id := range x.contributions[view.root] {
			path := x.Edges[id].Path
			if !view.tests && strings.HasSuffix(path, "_test.go") {
				continue
			}
			if !yield(path) {
				return
			}
		}
	}
}
