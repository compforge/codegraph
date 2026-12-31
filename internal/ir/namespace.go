package ir

import (
	"fmt"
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

// NamespaceDeclaration describes the document's own root. A source
// declaration already has a node and a declares edge. A synthetic root
// can have contributions from several documents.
type NamespaceDeclaration struct {
	Root                          Ref
	Kind                          pkg.NodeKind
	Name, QualifiedName, Language string
	Span                          Span
	Basis                         string
}

func (k NamespaceKey) Declare(qualifiedName string, span Span, basis string) *NamespaceDeclaration {
	return &NamespaceDeclaration{Root: k.Ref(), Kind: k.Kind, Name: k.Name, QualifiedName: qualifiedName, Language: k.Language, Span: span, Basis: basis}
}

// +spec=Only ownership fixed by the document survives a solve. Parent
// packages and display qualification can change as more documents arrive.
// +link=component://docs/ir/README.md#声明与符号身份
func (x *Index) declareNamespace(path string, f Facts) error {
	ns := f.Namespace
	if ns == nil {
		return nil
	}
	root := ns.Root
	span := ns.Span
	if root.IsDeclaration() {
		if root.Path != path || root.Declaration < 0 || root.Declaration >= len(f.Declarations) {
			return fmt.Errorf("%s: invalid namespace root %v", path, root)
		}
		span = f.Declarations[root.Declaration].Span
	} else {
		if _, ok := x.Nodes[root]; !ok {
			x.RegisterNode(Node{Node: root.Node(), NodeKind: ns.Kind, Language: ns.Language, Name: ns.Name, QualifiedName: ns.QualifiedName})
		}
		x.AddEvidence(
			EdgeKey{Source: DocumentRef(path), Target: root, Kind: pkg.Declares, Path: path, Span: span},
			Evidence{Confidence: Exact, Basis: ns.Basis},
		)
	}
	x.Roots[path] = root
	x.AddEvidence(
		EdgeKey{Source: DocumentRef(path), Target: root, Kind: pkg.InNamespace, Path: path, Span: span},
		Evidence{Confidence: Exact, Basis: "document_namespace"},
	)
	return x.Err()
}
