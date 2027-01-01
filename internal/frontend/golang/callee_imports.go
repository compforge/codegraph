package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/qiankunli/GoGraph/ds"
)

// PackageImports joins declarations across files before go/types has a
// complete package. The sets express possible dependencies, never bindings.
// +link=component://docs/frontend/go.md#声明与组织
func PackageImports(ctx context.Context, files []ir.Facts, caller ir.Ref) (map[string]ir.ImportDemand, error) {
	groups := ds.New[ir.Ref]()
	names := make(map[string][]ir.Ref)
	methods := make(map[string][]ir.Ref)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(f.Issues) != 0 {
			return nil, nil
		}
		for i, d := range f.Declarations {
			ref := ir.DeclarationRef(f.Path, i)
			if d.Parent >= 0 {
				groups.Union(ref, ir.DeclarationRef(f.Path, d.Parent))
				continue
			}
			if d.Kind == "variable" || d.Name == "init" || d.Name == "func" {
				groups.Union(ref, caller)
			}
			if d.Receiver != "" {
				methods[d.Name] = append(methods[d.Name], ref)
			} else {
				names[d.Name] = append(names[d.Name], ref)
			}
		}
	}
	for _, f := range files {
		join := func(r ir.Reference) {
			owner := caller
			if r.Owner >= 0 {
				owner = ir.DeclarationRef(f.Path, r.Owner)
			}
			switch i, state := f.Local(r); state {
			case ir.Shadowed:
				return
			case ir.Bound:
				groups.Union(owner, ir.DeclarationRef(f.Path, i))
			default:
				// A later sibling can supply any matching method or name.
				candidates := names[r.Name]
				if r.Member || r.Receiver != "" {
					candidates = methods[r.Name]
				}
				for _, ref := range candidates {
					groups.Union(owner, ref)
				}
			}
		}
		for _, r := range f.References {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			join(r)
		}
		if f.Predeclared != nil {
			for _, r := range f.Predeclared.Uses {
				join(r)
			}
		}
	}
	out := make(map[string]ir.ImportDemand)
	for _, f := range files {
		if len(f.Imports) > 0 {
			out[f.Path] = qualifierDemand(f, func(owner int) bool {
				return owner < 0 || groups.Connected(caller, ir.DeclarationRef(f.Path, owner))
			})
		}
	}
	return out, ctx.Err()
}

// Only a package selector can prove an import unused by the requested
// declarations. Shadowing locals, blank imports and dot imports cannot.
func qualifierDemand(f ir.Facts, needed func(int) bool) ir.ImportDemand {
	used := map[string]bool{}
	for _, r := range f.References {
		if _, ok := f.MemberReceivers[r.Span]; ok {
			used[r.Receiver] = used[r.Receiver] || needed(r.Owner)
		}
	}
	demand := make(ir.ImportDemand, len(f.Imports))
	for i, imp := range f.Imports {
		if imp.Alias == "" {
			continue
		}
		required, seen := used[imp.Alias]
		if imp.Form != ir.FormNamespace || !seen || required {
			demand[i].Kind = ir.AllExports
		}
		delete(used, imp.Alias)
	}
	// The declared package name can differ from the import path. Until the
	// packages are loaded, any implicit import could supply a needed qualifier.
	implicit := false
	for _, required := range used {
		implicit = implicit || required
	}
	for i, imp := range f.Imports {
		if imp.Alias == "" {
			_, seen := used[imp.Binding]
			if implicit || !seen {
				demand[i].Kind = ir.AllExports
			}
		}
	}
	return demand
}
