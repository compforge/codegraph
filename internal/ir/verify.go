package ir

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/pkg"
)

// Verify checks the completed graph before any consumer obtains a View.
// +spec=Check the uses retained by the plan, including unresolved sites and
// bindings without roles. Neither absent uses nor missing roles imply errors.
// +link=component://docs/ir/README.md#声明与符号身份
func (g *Result) Verify(ctx context.Context) error {
	x := g.Index
	if err := x.verifySymbols(ctx); err != nil {
		return err
	}
	for path, uses := range g.Uses {
		f, ok := x.Files[path]
		if !ok {
			return fmt.Errorf("%s: uses outside build scope", path)
		}
		for i := range uses {
			if err := ctx.Err(); err != nil {
				return err
			}
			u := &uses[i]
			if err := x.verifyUse(&f, u); err != nil {
				return fmt.Errorf("%s: %s use ordinal %d: %w", path, u.Form, u.Ordinal, err)
			}
		}
	}
	for _, edge := range x.Edges {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, source := x.Nodes[edge.Source]
		_, target := x.Nodes[edge.Target]
		if !source || !target {
			return fmt.Errorf("analysis relation has unregistered endpoint: kind=%s path=%s start=%d", edge.RelationKind, edge.Path, edge.Span.Start)
		}
	}
	return ctx.Err()
}

func (x *Index) verifySymbols(ctx context.Context) error {
	count := 0
	for path, f := range x.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		for n, group := range f.DeclarationGroups {
			if len(group) < 2 {
				return fmt.Errorf("%s: invalid declaration group %d", path, n)
			}
			anchor := DeclarationRef(path, group[0])
			s := x.groups[anchor]
			if s == nil || s.ID.Anchor != anchor || len(s.Declarations) != len(group) {
				return fmt.Errorf("%s: inconsistent symbol for group %d at ordinal %d", path, n, group[0])
			}
			for i, ordinal := range group {
				ref := DeclarationRef(path, ordinal)
				if _, ok := x.Nodes[ref]; !ok || s.Declarations[i] != ref || x.groups[ref] != s {
					return fmt.Errorf("%s: inconsistent declaration group %d member ordinal %d", path, n, ordinal)
				}
				count++
			}
		}
	}
	if count != len(x.groups) {
		return fmt.Errorf("symbol index has %d declarations, expected %d", len(x.groups), count)
	}
	return nil
}

func (x *Index) verifyUse(f *Facts, u *Use) error {
	if !u.validSyntax(f) || u.Owner < -1 || u.Owner >= len(f.Declarations) {
		return fmt.Errorf("invalid syntax or owner %d", u.Owner)
	}
	if u.Qualifier != nil && (u.Form != pkg.Calls || u.Direct != nil || f.Calls[u.Ordinal].Receiver == "" || !x.namespaceImport(f.Path, *u.Qualifier)) {
		return fmt.Errorf("invalid namespace qualifier %+v", *u.Qualifier)
	}
	if u.Direct != nil {
		if _, ok := x.Nodes[*u.Direct]; !ok {
			return fmt.Errorf("unregistered direct binding %+v", *u.Direct)
		}
	}
	for _, b := range u.Bindings {
		if _, ok := x.Nodes[b.Target]; !ok {
			return fmt.Errorf("unregistered target %+v", b.Target)
		}
	}
	switch u.Origin {
	case pkg.OriginRepository:
		if len(u.Bindings) > 0 && u.Status == x.repositoryStatus(u.Bindings) {
			return nil
		}
	case pkg.OriginBuiltin, pkg.OriginExternal:
		if len(u.Bindings) == 0 && u.Status == pkg.StatusResolved {
			return nil
		}
	case pkg.OriginUnknown:
		if len(u.Bindings) == 0 && (u.Status == pkg.StatusDynamic || u.Status == pkg.StatusUnsupported || u.Status == pkg.StatusUnresolved) {
			return nil
		}
	}
	return fmt.Errorf("inconsistent resolution %s/%s with %d bindings", u.Origin, u.Status, len(u.Bindings))
}

func (s UseSite) validSyntax(f *Facts) bool {
	i := s.Ordinal
	if i < 0 {
		return false
	}
	switch s.Form {
	case pkg.Calls:
		return i < len(f.Calls)
	case pkg.Extends, pkg.Implements:
		return i < len(f.TypeRelations) && f.TypeRelations[i].Kind == string(s.Form)
	case pkg.UsesResource:
		return i < len(f.ResourceReferences)
	default:
		return i < len(f.References) && f.References[i].UseKind() == s.Form
	}
}
