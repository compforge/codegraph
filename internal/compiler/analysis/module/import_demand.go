package module

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// ImportDemand retains prerequisites and imports connected to a callable.
// Missing evidence widens discovery. It cannot rule out a dependency.
func ImportDemand(ctx context.Context, f ir.Facts, target int) (ir.ImportDemand, error) {
	if f.Lexical == nil || len(f.Imports) == 0 || len(f.Issues) > 0 {
		return nil, nil
	}

	needed, err := connectedDeclarations(ctx, f, target)
	if err != nil || needed == nil {
		return nil, err
	}
	used := make(map[ir.ImportSite]bool)
	demand := make(ir.ImportDemand, len(f.Imports))
	for _, r := range f.References {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name, space := r.Name, r.Space()
		if r.BindingRoot != "" {
			name = r.BindingRoot
		} else if r.Receiver != "" {
			name, _, _ = strings.Cut(r.Receiver, ".")
			space = space.Root(r.Receiver)
		} else if r.Member || r.ComputedReceiver {
			continue
		}
		site, ok := f.Lexical.InlineImport(r.Span)
		if !ok {
			bindings := f.Lexical.LookupIn(name, r.Span, space)
			if !ir.HasImport(bindings) {
				continue
			}
			if len(bindings) != 1 {
				return nil, nil
			}
			site = bindings[0].Item
		}

		used[site] = true
		if r.Owner < 0 || needed[r.Owner] {
			demand[site.Import] = true
		}
	}
	for i, imp := range f.Imports {
		if len(imp.Bindings) == 0 {
			demand[i] = true
		}
		for j, b := range imp.Bindings {
			if b.ReExport || b.Form == ir.FormWildcard || !used[ir.ImportSite{Import: i, Binding: j}] {
				demand[i] = true
				break
			}
		}
	}
	return demand, nil
}

func connectedDeclarations(ctx context.Context, f ir.Facts, target int) ([]bool, error) {
	// Keep lexical owners together. Follow local links in both directions:
	// the caller of a function can supply a callback or receiver value.
	links := make([][]int, len(f.Declarations))
	needed := make([]bool, len(links))
	var work []int
	retain := func(i int) {
		if !needed[i] {
			needed[i] = true
			work = append(work, i)
		}
	}
	link := func(a, b int) {
		if a < 0 {
			retain(b)
		} else if a != b {
			links[a] = append(links[a], b)
			links[b] = append(links[b], a)
		}
	}
	retain(target)
	for i, d := range f.Declarations {
		if d.Parent >= 0 {
			link(d.Parent, i)
		} else if !d.IsCallable() {
			retain(i)
		}
	}
	for _, r := range f.References {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i, state := f.Local(r); state == ir.Bound {
			link(r.Owner, i)
		} else if state == ir.Candidates {
			return nil, nil
		}
	}
	for len(work) > 0 {
		i := work[0]
		work = work[1:]
		for _, other := range links[i] {
			retain(other)
		}
	}

	return needed, nil
}
