package emission

import (
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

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
