// Package pass defines the language-specific contributions to a compilation.
package pass

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

type Phase string

const (
	ModuleTargets       Phase = "module targets"
	ControlFlow         Phase = "control flow"
	ReachingDefinitions Phase = "reaching definitions"
	Exports             Phase = "exports"
	Imports             Phase = "imports"
	Receivers           Phase = "receivers"
	Heritage            Phase = "heritage"
	Contracts           Phase = "contracts"
	Names               Phase = "names"
	Signatures          Phase = "signatures"
	Callables           Phase = "callables"
	Expressions         Phase = "expressions"
	TypeNarrowing       Phase = "type narrowing"
	Members             Phase = "members"
	References          Phase = "references"
	Calls               Phase = "calls"
	Arguments           Phase = "arguments"
	Dispatch            Phase = "dispatch"
)

// Func receives the whole snapshot, the documents owned by this language,
// and the remaining evidence allowance. Rules are registered before compilation.
// +spec=Cross-pass state belongs to the semantic graph. Adapters are shared across builds.
// +link=component://docs/compiler.md
type Func func(ctx context.Context, graph *semantic.Graph, paths []string, limit int) error
type Set map[Phase]Func
