package ir

import (
	"errors"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

type Confidence = pkg.Confidence

const (
	Exact       = pkg.Exact
	Constrained = pkg.Constrained
	Speculative = pkg.Speculative
)

var ErrEvidenceLimit = errors.New("evidence limit reached")

var ErrEdgeLimit = errors.New("relation limit reached")

// Identity provenance is independent of an entity's logical roles.
type refKind uint8

const (
	invalidNode refKind = iota
	directoryNode
	documentNode
	declarationNode
	syntheticNode
)

// Ref addresses an entity by directory, document, declaration occurrence, or language-owned
// synthetic key. None of these identity forms implies a Namespace or Symbol role.
// +why=Gob needs all four fields. Encoding methods on Ref would also be
// promoted to BindingTarget and hide its independent Confidence.
type Ref struct {
	Path        string
	Declaration int
	Key         string
	Provenance  refKind
}

func DirectoryRef(path string) Ref {
	return Ref{Path: path, Declaration: -1, Provenance: directoryNode}
}
func DocumentRef(path string) Ref {
	return Ref{Path: path, Declaration: -1, Provenance: documentNode}
}
func DeclarationRef(path string, index int) Ref {
	return Ref{Path: path, Declaration: index, Provenance: declarationNode}
}
func SyntheticRef(key string) Ref { return Ref{Key: key, Provenance: syntheticNode} }
func SourceRef(path string, owner int) Ref {
	if owner < 0 {
		return DocumentRef(path)
	}
	return DeclarationRef(path, owner)
}
func (r Ref) IsDeclaration() bool  { return r.Provenance == declarationNode }
func (r Ref) IsDirectory() bool    { return r.Provenance == directoryNode }
func (r Ref) IsDocument() bool     { return r.Provenance == documentNode }
func (r Ref) SyntheticKey() string { return r.Key }

type Evidence struct {
	Basis      string
	Confidence Confidence
	Location   *SourceLocation
}

func (r Ref) To(target Ref) graph.Edge[Ref] { return graph.Edge[Ref]{Source: r, Target: target} }

// Edge contains all independent proofs of a relation at one source site.
// Confidence is derived from the strongest proof.
type Edge struct {
	graph.Edge[Ref]
	pkg.RelationKind
	SourceLocation
	Evidence   []Evidence
	Confidence Confidence
}

// Finding describes an analysis outcome for diagnostics. A dynamic call
// can have a finding even when all required evidence is present.
// +link=component://docs/ir/README.md#语义完整性
type Finding struct {
	pkg.Resolution
	Owner                                                  Ref          // Source of the semantic use or edge, when known.
	Module                                                 ModuleStatus // Only module specifier findings carry this state.
	Path, Code, Reference, Relation, Reason, ImportFailure string
	DeferredImport                                         string
	Span                                                   Span
}

func EnclosingDeclaration(f Facts, span Span) int {
	owner, size := -1, len(f.Source)+1
	for i, d := range f.Declarations {
		if d.Start <= span.Start && d.End >= span.End && d.End-d.Start < size {
			owner, size = i, d.End-d.Start
		}
	}
	return owner
}

type BindingTarget struct {
	Ref
	Confidence Confidence
}
