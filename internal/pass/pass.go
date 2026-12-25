// Package pass defines the language-specific contributions to a compilation.
package pass

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// Plan declares the steps and discovery rules contributed by one compiler.
// +spec=The adapter owns local order. Only the shared operations synchronize units.
// +link=component://docs/pass.md#编译顺序
type Plan struct {
	Prepare        []Step // before export linking
	Link           []Step // before hierarchy indexing
	Bind           []Step // before application classification
	PrepareCalls   []Step // before the call resolution checkpoint
	Calls          ir.CallStrategy
	DiscoveryRules ir.DiscoveryRules
}

type Step struct {
	Name string
	Run  Func
}

// Func receives the whole snapshot, the documents owned by this language,
// and the remaining evidence allowance. Rules are registered before compilation.
// +spec=Semantic facts belong to the graph. A fresh plan may also hold private SDK objects for this compilation.
// +link=component://docs/compiler.md
type Func func(ctx context.Context, graph *ir.Graph, paths []string, limit int) error
