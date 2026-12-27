package emission

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// DocumentID identifies a document node by its snapshot-relative logical path.
func DocumentID(name string) string { return "document:" + name }

// DeclarationID is shared by early detached results and published nodes.
func DeclarationID(path string, kind pkg.NodeKind, qualifiedName string, start int) string {
	return "node:" + Identity(path, kind, qualifiedName, start)
}

func Identity(parts ...any) string {
	b, _ := json.Marshal(parts)
	h := sha256.Sum256(b)
	return fmt.Sprintf("%x", h[:])
}

func Location(f ir.SourceFile, span ir.Span) pkg.Location {
	line, col := f.Position(span.Start)
	endLine, endCol := f.Position(span.End)
	return pkg.Location{Path: f.Path, StartByte: span.Start, EndByte: span.End, Line: line, Column: col, EndLine: endLine, EndColumn: endCol}
}

func LocationPtr(f ir.SourceFile, span ir.Span) *pkg.Location {
	loc := Location(f, span)
	return &loc
}

func Manifest(f ir.SourceFile) *pkg.Manifest {
	m := f.Manifest()
	if m == nil {
		return nil
	}

	out := &pkg.Manifest{Format: m.Format, Name: m.Name, Version: m.Version, Project: m.Project, BuildSystem: m.BuildSystem, Workspace: m.Workspace}
	if m.NameSpan.End > m.NameSpan.Start {
		out.NameLocation = LocationPtr(f, m.NameSpan)
	}
	if m.VersionSpan.End > m.VersionSpan.Start {
		out.VersionLocation = LocationPtr(f, m.VersionSpan)
	}
	return out
}

func Documentation(f ir.SourceFile, docs []ir.Documentation) []pkg.Documentation {
	var out []pkg.Documentation
	for _, doc := range docs {
		out = append(out, pkg.Documentation{Text: doc.Text, Location: Location(f, doc.Span)})
	}
	return out
}

// DirectoryID identifies a directory by its snapshot-relative path; "." is root.
func DirectoryID(path string) string { return "directory:" + path }
