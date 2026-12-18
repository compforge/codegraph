// Package adapters defines the language front end and its semantic contributions.
package adapters

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/pass"
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// Extractor borrows the tree for this call only; returned facts must be detached.
type Extractor interface {
	Extract(context.Context, ir.Facts, *gts.Tree, grammars.LangEntry) (ir.Facts, error)
}
type Organizer interface {
	Organize(context.Context, ir.BuildScope) (ir.Organization, error)
}

type Capability struct {
	Entrypoints                                                                           bool
	Documentation                                                                         bool
	Language                                                                              string
	Organizations, Declarations, SourceItems, References, Relations, Markers, Limitations []string
}
type Adapter struct {
	Extractor Extractor
	Organizer Organizer
	Passes    pass.Set
	Describe  func(grammars.LangEntry) Capability
}
