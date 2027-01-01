// Package extension defines the per-compilation contract between the
// frontend and the compiler. Resolvers are never part of persisted IR.
package extension

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/resource"
)

// Input transfers the admitted graph and language extensions to one solve.
// Compiler passes enrich this graph in place.
// +spec=The pipeline needs neither a registry nor the original file dialects.
// +link=component://AGENTS.md#模型与职责
type Input struct {
	Graph *ir.Graph
	Units []Unit
}

type Unit struct {
	Name      string
	Paths     []string
	Organizer Organizer
	Pipeline  Pipeline
}

// Organizer enriches the current solve with relationships and names
// that require context beyond the individual document.
type Organizer func(context.Context, *ir.Graph, []string) error

// PackageImports selects imports by original ordinal for a callable in
// a shared namespace. A missing entry keeps all imports of that file.
type PackageImports func(context.Context, []ir.Facts, ir.Ref) (map[string]ir.ImportDemand, error)

// Pipeline declares the passes and discovery rules contributed by one language adapter.
// +spec=The adapter owns local order. Only the shared operations synchronize units.
// +link=component://docs/compiler/pipeline.md#编译顺序
type Pipeline struct {
	// State is shared by passes in this unit. Its last consumer may release
	// it early. The compiler also releases it when preparation exits.
	State          resource.Resource
	Prepare        []Pass // before export linking
	Link           []Pass // before hierarchy indexing
	Bind           []Pass // before application classification
	PrepareCalls   []Pass // before the call resolution checkpoint
	Calls          []ir.CallOperation
	DiscoveryRules ir.DiscoveryRules
}

// Pass names a unit of work within a pipeline phase.
type Pass struct {
	Name string
	Run  PassFunc
}

// PassFunc receives the whole snapshot, the documents owned by this language,
// and the remaining evidence allowance. Rules are registered before compilation.
// +spec=Semantic facts belong to the graph. A pass may capture SDK objects private to this compilation.
// +link=component://docs/compiler/README.md
type PassFunc func(ctx context.Context, graph *ir.Graph, paths []string, limit int) error
