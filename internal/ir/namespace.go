package ir

import (
	"context"
	"maps"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// Namespace is an entity's logical member-organizing view, not a node kind or
// a second entity. The same view works for packages, modules and declarations.
// +spec=`Namespace membership comes only from contains; lexical visibility remains language-owned`
type Namespace struct {
	Owner Ref
	index *Index
}

func (x *Index) Namespace(owner Ref) Namespace { return Namespace{Owner: owner, index: x} }
func (n Namespace) Members(name string) []Ref  { return n.index.members[n.Owner][name] }

// AllMembers includes child namespaces as well as declarations, in stable name order.
func (n Namespace) AllMembers(yield func(string, Ref) bool) {
	members := n.index.members[n.Owner]
	for _, name := range slices.Sorted(maps.Keys(members)) {
		for _, ref := range members[name] {
			if !yield(name, ref) {
				return
			}
		}
	}
}

// AttachNamespaces publishes the organizer's document context as a graph fact.
// A root may be a declaration or a synthetic entity; source-location shape is
// not evidence of ownership. Language adapters determine roots, not path splitting.
func (x *Index) AttachNamespaces(ctx context.Context, names []string, contributions []Edge) error {
	// Collect per-document spans as organizers contribute edges. A shared
	// package can have a different declaration site in every document.
	spans := map[string]Span{}
	for _, edge := range contributions {
		if err := ctx.Err(); err != nil {
			return err
		}
		x.Add(edge)
		if edge.RelationKind == pkg.Declares && edge.Source == DocumentRef(edge.Path) && x.Roots[edge.Path] == edge.Target {
			if _, exists := spans[edge.Path]; !exists {
				spans[edge.Path] = edge.Span
			}
		}
	}
	for _, p := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		root, ok := x.Roots[p]
		if !ok {
			continue
		}
		span, located := spans[p]
		if root.IsDeclaration() && root.Path == p {
			if loc := x.Nodes[root].Location; loc != nil {
				span, located = loc.Span, true
			}
		}
		if !located {
			span = Span{End: len(x.Files[p].Source)}
		}
		x.Add(Edge{Edge: DocumentRef(p).To(root), RelationKind: pkg.InNamespace, Path: p, Span: span, Confidence: Exact, Basis: "document_namespace"})
	}
	return nil
}

// AttachNamespaceMembers resolves ownership that depends on this solve's
// organization. Receiver methods acquire owners during binding.
func (x *Index) AttachNamespaceMembers(ctx context.Context, names []string) error {
	for _, p := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := x.Files[p]
		x.attachExports(f)
		owner, ok := x.Roots[p]
		if !ok {
			continue
		}
		for i, d := range f.Declarations {
			if d.Parent >= 0 || d.Receiver != "" {
				continue
			}
			target := DeclarationRef(p, i)
			if owner != target {
				x.Add(Edge{Edge: owner.To(target), RelationKind: pkg.Contains, Confidence: Exact, Basis: "namespace_member", Path: p, Span: d.Span})
			}
		}
	}
	return nil
}
