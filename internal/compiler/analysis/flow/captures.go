package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// RefineCaptures retains a closure creation read only if no continuation
// can change the captured storage. Each body has independent control flow.
// +link=component://docs/compiler/analysis.md#闭包捕获
func RefineCaptures(ctx context.Context, g *ir.Graph, cfg ir.ControlFlow, captures map[ir.Span]bool) error {
	for i, first := range cfg.Entries {
		body := cfg.Body(i)
		reads := make([]captureRead, 0, 16)
		for j := range body {
			if err := ctx.Err(); err != nil {
				return err
			}
			b := &body[j]
			if err := g.ChargeFlow(1 + len(b.Accesses)); err != nil {
				return err
			}
			start := filterLocal(b, captures)
			if len(b.Successors) == 0 {
				continue
			}
			for k, a := range b.Accesses[start:] {
				if a.Kind == ir.LoadName && captures[a.Span] {
					reads = append(reads, captureRead{block: first + j, access: start + k})
				}
			}
		}
		if len(reads) > 0 {
			if err := checkCaptures(ctx, g, cfg, i, reads); err != nil {
				return err
			}
			removeUnstable(cfg.Blocks, reads)
		}
	}
	return ctx.Err()
}

// Drop reads invalidated in their own block before considering successors.
// Compact into the suffix during the backwards walk, then return the start
// of the range that may still contain captures.
func filterLocal(b *ir.BasicBlock, captures map[ir.Span]bool) int {
	first := 0
	for first < len(b.Accesses) {
		a := b.Accesses[first]
		if a.Kind == ir.LoadName && captures[a.Span] {
			break
		}
		first++
	}
	if first == len(b.Accesses) {
		return first
	}
	written := make(map[ir.FlowVariable]bool)
	keep := len(b.Accesses)
	for i := len(b.Accesses) - 1; i >= first; i-- {
		a := b.Accesses[i]
		if a.Kind != ir.LoadName {
			written[a.Variable] = true
		} else if captures[a.Span] && (b.Barrier != ir.NoBarrier || written[a.Variable]) {
			continue
		}
		keep--
		b.Accesses[keep] = a
	}
	if keep != first {
		b.Accesses = append(b.Accesses[:first], b.Accesses[keep:]...)
	}
	return first
}

type captureRead struct {
	block, access int
	unstable      bool
}

func checkCaptures(ctx context.Context, g *ir.Graph, cfg ir.ControlFlow, entry int, reads []captureRead) error {
	blocks := cfg.Blocks
	var groups map[ir.FlowVariable][]int
	if len(reads) > 1 {
		groups = make(map[ir.FlowVariable][]int)
		for i, r := range reads {
			v := blocks[r.block].Accesses[r.access].Variable
			groups[v] = append(groups[v], i)
		}
	}
	// Process variables in first-read order, including on budget failure.
	first, body := cfg.Entries[entry], cfg.Body(entry)
	var writes writeReachability
	for i, r := range reads {
		v := blocks[r.block].Accesses[r.access].Variable
		group := groups[v]
		if len(group) < 2 {
			changed, err := MayWriteAfter(ctx, g, blocks, r.block, r.access)
			if err != nil {
				return err
			}
			reads[i].unstable = changed
			continue
		}
		if group[0] != i {
			continue
		}
		if writes.graph == nil {
			writes.graph = cfg.BodyGraph(entry)
			if err := writes.graph.Analyze(ctx); err != nil {
				return err
			}
			defer writes.graph.Release()
			n := len(body)
			writes.state = make([]writeState, n)
			writes.queue = make([]int, 0, n)
		}
		if err := writes.analyze(ctx, g, body, first, v); err != nil {
			return err
		}
		for _, j := range group {
			read := &reads[j]
			read.unstable = writes.state[read.block-first] == successorWrite
		}
	}
	return nil
}

// Decide against the original access order before compacting a block.
func removeUnstable(blocks []ir.BasicBlock, reads []captureRead) {
	for len(reads) > 0 {
		at := reads[0].block
		accesses := blocks[at].Accesses
		keep := accesses[:0]
		from := 0
		for len(reads) > 0 && reads[0].block == at {
			r := reads[0]
			reads = reads[1:]
			if r.unstable {
				keep = append(keep, accesses[from:r.access]...)
				from = r.access + 1
			}
		}
		if from > 0 {
			blocks[at].Accesses = append(keep, accesses[from:]...)
		}
	}
}

type writeState uint8

const (
	noWrite writeState = iota
	localWrite
	successorWrite
)

// One predecessor index and reusable scratch per body.
type writeReachability struct {
	graph *ir.FlowGraph
	state []writeState
	queue []int
}

// +spec=A local write before a surviving read matters only if a successor
// can lead back to it. Seed each write or barrier once. A predecessor already
// queued as a seed can still acquire a successor write through a cycle.
// +link=component://docs/compiler/analysis.md#闭包捕获
func (w *writeReachability) analyze(ctx context.Context, g *ir.Graph, blocks []ir.BasicBlock, first int, variable ir.FlowVariable) error {
	state, queue := w.state, w.queue[:0]
	clear(state)
	for i, b := range blocks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := g.ChargeFlow(1 + len(b.Accesses) + len(b.Successors)); err != nil {
			return err
		}
		if b.Barrier != ir.NoBarrier || slices.ContainsFunc(b.Accesses, func(a ir.FlowAccess) bool {
			return a.Kind != ir.LoadName && a.Variable == variable
		}) {
			state[i] = localWrite
			queue = append(queue, i+first)
		}
	}
	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		for edge := range w.graph.Incoming(queue[head]) {
			i := edge.From - first
			if state[i] == noWrite {
				queue = append(queue, edge.From)
			}
			state[i] = successorWrite
		}
	}
	return nil
}
