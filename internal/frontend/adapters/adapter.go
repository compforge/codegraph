// Package adapters defines the language front end and its semantic contributions.
package adapters

import (
	"context"
	"time"

	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/ir"
)

// Extractor owns parsing a document. Only detached single-file facts may escape.
// Project-wide compiler results belong to the current compilation's passes.
type Extractor func(context.Context, ir.Facts, time.Duration) (ir.Facts, error)

type Capability struct {
	Entrypoints                                                                           bool
	Documentation                                                                         bool
	Language                                                                              string
	Organizations, Declarations, SourceItems, References, Relations, Markers, Limitations []string
}
type Adapter struct {
	Extractor      Extractor
	Organizer      extension.Organizer
	PackageImports extension.PackageImports
	// Configure contributes project metadata even at O0. Prepare runs once
	// per active unit with the complete snapshot and its owned paths in lexical order.
	Configure func(*ir.AnalysisScope, []string) []ir.Finding
	Prepare   func(*ir.AnalysisScope, []string)
	// Pipeline supplies the passes for this unit. Extraction and structure-only
	// builds skip it.
	Pipeline func() extension.Pipeline
	// CompileAs groups dialects under a registered compiler without changing
	// the language of the extracted documents.
	CompileAs string
	Describe  func(string) Capability
}
