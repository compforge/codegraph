// Package adapters defines the language front end and its semantic contributions.
package adapters

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/pass"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// Extractor borrows the tree for this call only; returned facts must be detached.
type Extractor interface {
	Extract(context.Context, semantic.Facts, *gts.Tree, grammars.LangEntry) (semantic.Facts, error)
}
type Organizer interface {
	Organize(context.Context, semantic.BuildScope) (semantic.Organization, error)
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
