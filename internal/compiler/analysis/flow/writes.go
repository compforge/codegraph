package flow

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// MayWriteAfter reports whether a continuation can change the storage read
// at the given block and access index. A barrier precludes a stability proof.
// +spec=Scan the starting block from the beginning if a back edge returns to it.
// +link=component://docs/compiler/analysis.md#闭包捕获
func MayWriteAfter(ctx context.Context, g *ir.Graph, blocks []ir.BasicBlock, start, access int) (bool, error) {
	cfg := ir.NewFlowGraph(blocks)
	variable := blocks[start].Accesses[access].Variable
	offset := access + 1
	queue := []int{start}
	seen := map[int]bool{}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		at := queue[0]
		b := blocks[at]
		queue = queue[1:]
		if err := g.ChargeFlow(1 + len(b.Accesses) - offset + len(b.Successors)); err != nil {
			return false, err
		}
		if b.Barrier != ir.NoBarrier {
			return true, nil
		}
		for _, a := range b.Accesses[offset:] {
			if a.Variable == variable && a.Kind != ir.LoadName {
				return true, nil
			}
		}
		offset = 0
		for edge := range cfg.Outgoing(at) {
			if !seen[edge.To] {
				seen[edge.To] = true
				queue = append(queue, edge.To)
			}
		}
	}
	return false, nil
}
