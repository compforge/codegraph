package module

import (
	"context"
	"strings"

	"github.com/FlavioCFOliveira/GoGraph/ds"
	"github.com/compforge/codegraph/internal/ir"
)

// ImportDemand retains prerequisites and imports connected to a callable.
// Missing evidence widens discovery. It cannot rule out a dependency.
func ImportDemand(ctx context.Context, f ir.Facts, target int) (ir.ImportDemand, error) {
	if f.Lexical == nil || len(f.Imports) == 0 || len(f.Issues) > 0 {
		return nil, nil
	}

	groups, err := importGroups(ctx, f, target)
	if err != nil || groups == nil {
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
		if r.Owner < 0 || groups.Connected(target, r.Owner) {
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

// +spec=The target and file-level prerequisites share one set for this
// query. Local references connect both ways because callers can supply
// callbacks or receivers.
// +link=component://docs/scheduler.md#按声明查找直接调用
func importGroups(ctx context.Context, f ir.Facts, target int) (*ds.UnionFindSlice, error) {
	groups := ds.NewSlice(len(f.Declarations))
	for i, d := range f.Declarations {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if d.Parent >= 0 {
			groups.Union(d.Parent, i)
		} else if !d.IsCallable() {
			groups.Union(target, i)
		}
	}
	for _, r := range f.References {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch i, state := f.Local(r); state {
		case ir.Bound:
			owner := r.Owner
			if owner < 0 {
				owner = target
			}
			groups.Union(owner, i)
		case ir.Candidates:
			return nil, nil
		}
	}
	return groups, nil
}
