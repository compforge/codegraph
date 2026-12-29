// Package identity defines the keys of published graph nodes and relations.
package identity

import (
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/identity"
)

// DocumentKey and DirectoryKey use snapshot-relative paths. The root is ".".
type DocumentKey string
type DirectoryKey string

func (k DocumentKey) ID() string  { return "document:" + string(k) }
func (k DirectoryKey) ID() string { return "directory:" + string(k) }

// DeclarationKey is shared by detached declarations and emitted nodes.
type DeclarationKey struct {
	Path          string
	Kind          pkg.NodeKind
	QualifiedName string
	Start         int
}

func (k DeclarationKey) ID() string {
	e := identity.NewEncoder("declaration")
	e = e.AppendString(k.Path)
	e = e.AppendString(string(k.Kind))
	e = e.AppendString(k.QualifiedName)
	e = e.AppendInt(k.Start)
	return e.Sum("node:")
}

// SyntheticKey identifies an entity by its language-owned key.
type SyntheticKey string

func (k SyntheticKey) ID() string {
	e := identity.NewEncoder("synthetic")
	e = e.AppendString(string(k))
	return e.Sum("node:")
}

// OccurrenceKey remains stable when supplementing documents resolves a use.
// +spec=Identity includes the lexical role and spelling, independent of
// available targets, admitted owners and the strength of evidence.
// +link=component://docs/resource.md#结构化身份与图-id
type OccurrenceKey struct {
	Path           string
	Kind           pkg.NodeKind
	Role           pkg.RelationKind
	Start, End     int
	Name, Receiver string
}

func (k OccurrenceKey) ID() string {
	e := identity.NewEncoder("occurrence")
	e = e.AppendString(k.Path)
	e = e.AppendString(string(k.Kind))
	e = e.AppendString(string(k.Role))
	e = e.AppendInt(k.Start)
	e = e.AppendInt(k.End)
	e = e.AppendString(k.Name)
	e = e.AppendString(k.Receiver)
	return e.Sum("node:")
}
