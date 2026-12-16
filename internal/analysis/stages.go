package analysis

import (
	"context"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// Extractor borrows the tree for this call only; returned facts must be detached.
type Extractor interface {
	Extract(context.Context, Facts, *gts.Tree, grammars.LangEntry) (Facts, error)
}
type Organizer interface {
	Organize(context.Context, BuildScope) (Organization, error)
}

// Binder completes names, types and receiver ownership before any resolver runs.
type Binder interface {
	Bind(context.Context, BuildScope, *Index, int) (BindResult, error)
}

type Phase string

const (
	References Phase = "references"
	Calls      Phase = "calls"
	Arguments  Phase = "arguments"
	Dispatch   Phase = "dispatch"
)

type Pass func(context.Context, *SemanticGraph, int) error

// Each pass sees the completed output of its predecessors across all languages.
// Type queries share a snapshot worklist, including during member resolution.
type BindResult struct {
	Edges     []Edge
	Issues    []Gap
	Contracts func(context.Context, *SemanticGraph, int) ([]Edge, error)
	Passes    map[Phase]Pass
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
	Binder    Binder
	Describe  func(grammars.LangEntry) Capability
}
