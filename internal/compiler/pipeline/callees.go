package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/ir"
)

// CalleeDemand is the forward reachability state of one call query.
// The graph owns source facts. Keep only reached export names here, with
// nil denoting all exports and an absent path denoting an unseen module.
type CalleeDemand struct {
	exports map[string]map[string]bool
	root    string
}

func NewCalleeDemand(roots []string) *CalleeDemand {
	d := &CalleeDemand{exports: make(map[string]map[string]bool), root: roots[0]}
	for _, p := range roots[1:] {
		d.exports[p] = nil
	}
	return d
}

func (d *CalleeDemand) Imports(ctx context.Context, g *ir.Graph, caller ir.Ref, path string) (ir.ImportDemand, error) {
	f := g.Files[path]
	names, reached := d.exports[path]
	if path == d.root && !reached {
		return module.ImportDemand(ctx, f, caller.Declaration)
	}
	return module.ForwardImports(ctx, f, names)
}

// Follow joins evidence from every incoming path. A back edge into the
// original file may consume a different declaration than the selected one.
// +spec=Reopen a reached document only for new names or a widening to all.
// +link=component://docs/scheduler.md#按声明查找直接调用
func (d *CalleeDemand) Follow(site ir.ImportID, path string, imports ir.ImportDemand) bool {
	reached, known := d.exports[path]
	if known && reached == nil {
		return false
	}
	if path == d.root || site.Path == path || imports == nil || len(imports[site.Ordinal].Names) == 0 {
		d.exports[path] = nil
		return known || path == d.root
	}
	if !known {
		reached = map[string]bool{}
		d.exports[path] = reached
	}
	before := len(reached)
	for _, name := range imports[site.Ordinal].Names {
		reached[name] = true
	}
	return known && before != len(reached)
}

// CallableAt locates a unique declaration before choosing a search direction.
func CallableAt(f ir.Facts, offset int) (ir.Ref, error) {
	target := -1
	for i, d := range f.Declarations {
		if !d.IsCallable() || offset < d.NameSpan.Start || offset >= d.NameSpan.End {
			continue
		}
		if target >= 0 {
			return ir.Ref{}, fmt.Errorf("ambiguous callable at %s byte %d", f.Path, offset)
		}
		target = i
	}
	if target < 0 {
		return ir.Ref{}, fmt.Errorf("no callable declaration name at %s byte %d", f.Path, offset)
	}
	return ir.DeclarationRef(f.Path, target), nil
}
