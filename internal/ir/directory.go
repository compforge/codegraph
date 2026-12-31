package ir

import (
	"iter"
	"path"
	"slices"
)

// Ancestors yields the direct parent first and the snapshot root last.
func Ancestors(document string) iter.Seq[Ref] {
	return func(yield func(Ref) bool) {
		for dir, ok := DocumentRef(document).ParentDirectory(); ok; dir, ok = dir.ParentDirectory() {
			if !yield(dir) {
				return
			}
		}
	}
}

// ParentDirectory also applies to failed document paths during publication.
func (r Ref) ParentDirectory() (Ref, bool) {
	if r.Path == "." || (!r.IsDocument() && !r.IsDirectory()) {
		return Ref{}, false
	}
	return DirectoryRef(path.Dir(r.Path)), true
}

// DocumentsIn lists only direct children admitted to this preparation.
// +spec=The scheduler's candidates and language package membership are independent.
// +link=component://docs/ir/README.md#物理归属
func (s AnalysisScope) DocumentsIn(dir string) iter.Seq[string] {
	return slices.Values(s.documentsByDir[dir])
}

// PhysicalParent derives located_in from identity or declaration location.
// +spec=The root and declarations without a source location have no parent.
// +link=component://docs/ir/README.md#物理归属
func (n Node) PhysicalParent() (Ref, bool) {
	if n.Location != nil && n.NodeKind.IsDeclaration() {
		return DocumentRef(n.Location.Path), true
	}
	return n.Ref.ParentDirectory()
}
