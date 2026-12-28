// Package extension defines the per-compilation contract between the
// frontend and the compiler. Providers are never part of persisted IR.
package extension

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// Input is the complete front-end contribution for a single compilation.
// +spec=The pipeline needs neither a registry nor the original file dialects.
// +link=component://AGENTS.md#模型与职责
type Input struct {
	Scope ir.BuildScope
	Plan  ir.AnalysisPlan
	Units []Unit
}

type Unit struct {
	Name      string
	Paths     []string
	Organizer Organizer
	Passes    Plan
}

type Organizer interface {
	Organize(context.Context, ir.BuildScope) (ir.Organization, error)
}

// Plan declares the steps and discovery rules contributed by one language adapter.
// +spec=The adapter owns local order. Only the shared operations synchronize units.
// +link=component://docs/compiler/pipeline.md#编译顺序
type Plan struct {
	Prepare        []Step // before export linking
	Link           []Step // before hierarchy indexing
	Bind           []Step // before application classification
	PrepareCalls   []Step // before the call resolution checkpoint
	Calls          []ir.CallOperation
	DiscoveryRules ir.DiscoveryRules
}

type Step struct {
	Name string
	Run  Func
}

// Func receives the whole snapshot, the documents owned by this language,
// and the remaining evidence allowance. Rules are registered before compilation.
// +spec=Semantic facts belong to the graph. A fresh plan may also hold private SDK objects for this compilation.
// +link=component://docs/compiler/README.md
type Func func(ctx context.Context, graph *ir.Graph, paths []string, limit int) error
