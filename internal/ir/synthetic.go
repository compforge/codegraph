package ir

import (
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/identity"
)

// NamespaceKey names a module or package at a language-defined anchor.
// +spec=Supplementing a parent may qualify the display name without
// changing the entity referenced by earlier source contributions.
// +link=component://docs/resource.md#结构化身份与图-id
type NamespaceKey struct {
	Language     string
	Kind         pkg.NodeKind
	Anchor, Name string
}

func (k NamespaceKey) Ref() Ref {
	enc := identity.NewEncoder("namespace").AppendString(k.Language).
		AppendString(string(k.Kind)).AppendString(k.Anchor).AppendString(k.Name)
	return SyntheticRef(enc.Key())
}

func (k NamespaceKey) Node(qualifiedName string) Node {
	return Node{Node: k.Ref().Node(), NodeKind: k.Kind, Name: k.Name, QualifiedName: qualifiedName, Language: k.Language}
}

// Keep synthetic keys compact in Ref. IR equality compares the full
// encoding, and the backend hashes it only when publishing the node.
func ImportItemRef(path string, imp, binding int) Ref {
	enc := identity.NewEncoder("import-item").AppendString(path).AppendInt(imp).AppendInt(binding)
	return SyntheticRef(enc.Key())
}

func ExportItemRef(path string, item int) Ref {
	enc := identity.NewEncoder("export-item").AppendString(path).AppendInt(item)
	return SyntheticRef(enc.Key())
}

func (at PropertySite) Ref() Ref {
	enc := identity.NewEncoder("literal-property").AppendString(at.Path).AppendInt(at.Key.Start)
	return Ref{Path: at.Path, Declaration: -1, Provenance: syntheticNode, Key: enc.Key()}
}
