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

type Phase string

const (
	ModuleTargets Phase = "module targets"
	Imports       Phase = "imports"
	Receivers     Phase = "receivers"
	Heritage      Phase = "heritage"
	Contracts     Phase = "contracts"
	References    Phase = "references"
	Calls         Phase = "calls"
	Arguments     Phase = "arguments"
	Dispatch      Phase = "dispatch"
)

// Pass receives the whole snapshot, the documents owned by this language,
// and the remaining evidence allowance. Rules are registered before compilation.
// +spec=Cross-pass state belongs to the semantic graph. Adapters are shared across builds.
// +link=component://docs/build.md
type Pass func(ctx context.Context, graph *SemanticGraph, paths []string, limit int) error
type Passes map[Phase]Pass

type Capability struct {
	Entrypoints                                                                           bool
	Documentation                                                                         bool
	Language                                                                              string
	Organizations, Declarations, SourceItems, References, Relations, Markers, Limitations []string
}
type Adapter struct {
	Extractor Extractor
	Organizer Organizer
	Passes    Passes
	Describe  func(grammars.LangEntry) Capability
}
