// Package pass defines the language-specific contributions to a compilation.
package pass

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// ID identifies a pass. The constants below are language contribution points.
type ID string

const (
	ModuleTargets       ID = "module targets"
	ControlFlow         ID = "control flow"
	ReachingDefinitions ID = "reaching definitions"
	Exports             ID = "exports"
	Imports             ID = "imports"
	Receivers           ID = "receivers"
	Heritage            ID = "heritage"
	Contracts           ID = "contracts"
	Names               ID = "names"
	Signatures          ID = "signatures"
	Callables           ID = "callables"
	MemberFlow          ID = "member flow"
	GuardOperands       ID = "guard operands"
	FlowConditions      ID = "flow conditions"
	TypeNarrowing       ID = "type narrowing"
	Inference           ID = "inference"
	MemberEvidence      ID = "member evidence"
	Members             ID = "members"
	References          ID = "references"
	Calls               ID = "calls"
	Arguments           ID = "arguments"
	Dispatch            ID = "dispatch"
	TypeRoles           ID = "type roles"
)

// Func receives the whole snapshot, the documents owned by this language,
// and the remaining evidence allowance. Rules are registered before compilation.
// +spec=Cross-pass state belongs to the semantic graph. Adapters are shared across builds.
// +link=component://docs/compiler.md
type Func func(ctx context.Context, graph *ir.Graph, paths []string, limit int) error
type Set map[ID]Func
