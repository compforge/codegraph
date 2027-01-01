package module

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/qiankunli/GoGraph/ds"
)

// ImportDemand retains prerequisites and imports connected to a callable.
func ImportDemand(ctx context.Context, f ir.Facts, target int) (ir.ImportDemand, error) {
	if f.Lexical == nil || len(f.Imports) == 0 || len(f.Issues) > 0 {
		return f.DemandImports(ir.AllExports), nil
	}
	return selectImports(ctx, f, []int{target}, ir.Demand{Kind: ir.AllExports})
}

// ForwardImports follows named forwarding items and reuses the caller's
// local connectivity analysis for explicitly exported functions. Uncertain
// local identity retains ordinary imports, including callback providers.
// +link=component://docs/scheduler.md#按声明查找直接调用
func ForwardImports(ctx context.Context, f ir.Facts, demand ir.Demand) (ir.ImportDemand, error) {
	switch demand.Kind {
	case ir.NoDemand, ir.DependencyClosure:
		return f.DemandImports(demand.Kind), nil
	}
	if len(f.Imports) == 0 || !f.HasStaticBindings() {
		return f.DemandImports(ir.AllExports), nil
	}
	names := demand.Names
	var targets []int
	matched := map[string]bool{}
	for _, item := range f.ExportItems {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !names[item.Name] {
			continue
		}
		if item.TypeOnly || item.Local == "" || matched[item.Name] {
			return f.DemandImports(ir.AllExports), nil
		}
		matched[item.Name] = true
		local := f.Lexical.Declared(0, item.Local, ir.ValueSpace)
		if len(local) == 1 && local[0].Target >= 0 && !ir.HasImport(local) && f.Declarations[local[0].Target].IsCallable() {
			targets = append(targets, local[0].Target)
		}
	}
	// Narrow ordinary imports only when every requested local export is a known callable.
	if len(targets) != len(matched) || len(f.Issues) > 0 {
		targets = nil
	}
	for _, imp := range f.Imports {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, b := range imp.Bindings {
			if !b.ReExport {
				continue
			}
			if b.Form != ir.FormNamed || b.Local == "" || b.Name == "" {
				return f.DemandImports(ir.AllExports), nil
			}
			if names[b.Local] {
				if b.TypeOnly || matched[b.Local] {
					return f.DemandImports(ir.AllExports), nil
				}
				matched[b.Local] = true
			}
		}
	}
	if len(matched) != len(names) {
		return f.DemandImports(ir.AllExports), nil
	}
	return selectImports(ctx, f, targets, demand)
}

func selectImports(ctx context.Context, f ir.Facts, targets []int, exports ir.Demand) (ir.ImportDemand, error) {
	var used map[ir.ImportSite]bool
	if len(targets) > 0 {
		var err error
		used, err = importUses(ctx, f, targets)
		if err != nil {
			return nil, err
		}
		if used == nil {
			return f.DemandImports(ir.AllExports), nil
		}
	}
	demand := make(ir.ImportDemand, len(f.Imports))
	for i, imp := range f.Imports {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(imp.Bindings) == 0 {
			demand[i].Kind = ir.AllExports
		}
		for j, b := range imp.Bindings {
			if b.ReExport {
				if exports.Kind == ir.NamedExports && !b.TypeOnly && !exports.Names[b.Local] {
					continue
				}
			} else if needed, seen := used[ir.ImportSite{Import: i, Binding: j}]; seen && !needed && b.Form != ir.FormWildcard {
				continue
			}
			if b.Form != ir.FormNamed || b.TypeOnly || b.Name == "" || b.Local == "" {
				demand[i] = ir.Demand{Kind: ir.AllExports}
				break
			}
			if demand[i].Kind == ir.NoDemand {
				demand[i] = ir.Demand{Kind: ir.NamedExports, Names: make(map[string]bool)}
			}
			demand[i].Names[b.Name] = true
		}
	}
	return demand, nil
}

func importUses(ctx context.Context, f ir.Facts, targets []int) (map[ir.ImportSite]bool, error) {
	target := targets[0]
	groups, err := importGroups(ctx, f, target)
	if err != nil || groups == nil {
		return nil, err
	}
	for _, t := range targets[1:] {
		groups.Union(target, t)
	}
	used := make(map[ir.ImportSite]bool)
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

		// Presence distinguishes an unrelated use from a binding with
		// no use evidence. One reachable use keeps the binding.
		used[site] = used[site] || r.Owner < 0 || groups.Connected(target, r.Owner)
	}
	return used, nil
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
