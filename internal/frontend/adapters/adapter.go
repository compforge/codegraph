// Package adapters defines the language front end and its semantic contributions.
package adapters

import (
	"context"
	"time"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/internal/compiler/pass"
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
	Extractor Extractor
	Organizer pass.Organizer
	// Configure contributes project metadata even at O0. Prepare runs once
	// per active unit with the complete snapshot and its owned paths.
	Configure func(*ir.BuildScope, []string) []ir.Gap
	Prepare   func(*ir.BuildScope, []string)
	// Passes supplies optional snapshot analyses. Extraction and structure-only
	// builds need no analysis state.
	Passes func() pass.Plan
	// CompileAs groups dialects under a registered compiler without changing
	// the language of the extracted documents.
	CompileAs string
	Describe  func(string) Capability
}
