package flow

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Two loops can each replace x. The intervening block runs once
// with both definitions from the first loop, before the second loop starts.
// +link=component://docs/compiler/analysis.md#数据流求解
func TestSuccessiveLoops(t *testing.T) {
	var cfg ir.ControlFlow
	x, y := ir.FlowVariable{Name: "x"}, ir.FlowVariable{Name: "y"}
	initial, first, second := ir.Span{Start: 1, End: 2}, ir.Span{Start: 3, End: 4}, ir.Span{Start: 5, End: 6}
	loop := func(at int, write ir.Span) int {
		head := cfg.Next(at)
		body, exit := cfg.Split(head, ir.Span{}, nil, true)
		cfg.Access(body, x, write, ir.StoreName)
		cfg.Connect(body, head)
		return exit
	}
	entry := cfg.Entry()
	cfg.Access(entry, x, initial, ir.StoreName)
	bridge := loop(entry, first)
	cfg.Access(bridge, y, ir.Span{Start: 4, End: 5}, ir.StoreName)
	cfg.Exit = loop(bridge, second)
	visits := 0
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	inputs, err := solveForward(t.Context(), g, cfg, forwardAnalysis[definitionState]{
		transfer: func(s definitionState, b ir.BasicBlock) {
			if b.Accesses[0].Variable == y {
				visits++
				if !slices.Equal(s[x].Sites, []ir.Span{initial, first}) {
					t.Fatalf("premature loop exit: %v", s[x])
				}
			}
			s.apply(b, nil, nil)
		},
		join: definitionState.join,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := inputs[cfg.Exit][x]; visits != 1 || got.MayBeUnbound || !slices.Equal(got.Sites, []ir.Span{initial, first, second}) {
		t.Fatalf("bridge visits=%d exit=%v", visits, got)
	}
}

// +case=A block isolated in the SCC projection still feeds a block
// outside the projection. A parallel edge does not duplicate its visit.
func TestFlowComponentOrder(t *testing.T) {
	var cfg ir.ControlFlow
	entry := cfg.Entry()
	left := cfg.Next(entry)
	cfg.Connect(left, left)
	middle := cfg.Next(entry)
	right := cfg.Next(entry)
	cfg.Connect(right, right)
	exit := cfg.Next(middle)
	cfg.Connect(middle, exit)
	visits := make([]int, len(cfg.Blocks))
	err := solveBlocks(t.Context(), cfg.Blocks, func(at int, schedule func(int)) error {
		visits[at]++
		if at == exit && visits[middle] != 1 {
			t.Fatal("exit ran before its predecessor")
		}
		if schedule != nil && visits[at] == 1 {
			for _, edge := range cfg.Blocks[at].Successors {
				schedule(edge.To)
			}
		}
		return nil
	})
	if err != nil || !slices.Equal(visits, []int{1, 2, 1, 2, 1}) {
		t.Fatal(visits, err)
	}
}

// +case=Cancellation during a loop stops before the downstream block.
func TestFlowComponentCancellation(t *testing.T) {
	var cfg ir.ControlFlow
	head := cfg.Entry()
	cfg.Connect(head, head)
	cfg.Next(head)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := solveBlocks(ctx, cfg.Blocks, func(at int, schedule func(int)) error {
		if at != head {
			t.Fatal("visited successor after cancellation")
		}
		cancel()
		schedule(head)
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// +case=The first pass through the loop still has a guard. A possible
// write on the back edge removes it at the exit, even for zero iterations.
// +link=component://docs/compiler/analysis.md#数据流求解
func TestLoopGuardConvergence(t *testing.T) {
	var cfg ir.ControlFlow
	x := ir.FlowVariable{Name: "x"}
	guard := ir.Guard{Variable: x, InstanceTest: ir.InstanceTest{Target: &ir.Type{Intrinsic: ir.String}}}
	yes, _ := cfg.Split(cfg.Entry(), ir.Span{}, &guard, true)
	before, after := ir.Span{Start: 1, End: 2}, ir.Span{Start: 5, End: 6}
	cfg.Access(yes, x, before, ir.LoadName)
	head := cfg.Next(yes)
	body, exit := cfg.Split(head, ir.Span{}, nil, true)
	cfg.Access(body, x, ir.Span{Start: 3, End: 4}, ir.StoreName)
	cfg.Connect(body, head)
	cfg.Access(exit, x, after, ir.LoadName)
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	g.Preparation.GuardFlows["file"] = cfg
	if err := FindConditions(t.Context(), g, []string{"file"}, 10); err != nil {
		t.Fatal(err)
	}
	cond := g.Preparation.Conditions["file"]
	if len(cond[before]) != 1 || len(cond[after]) != 0 {
		t.Fatal(cond)
	}
}

// +case=The join is numbered before the second arm. Both arms must
// contribute before the join runs, and the back edge must settle before
// the next loop starts.
// +link=component://docs/compiler/analysis.md#数据流求解
func TestLoopReversePostorder(t *testing.T) {
	var cfg ir.ControlFlow
	entry := cfg.Entry()
	want := []int{entry}
	at := entry
	for range 2 {
		head := cfg.Next(at)
		left := cfg.Next(head)
		join := cfg.Next(left)
		right := cfg.Next(head)
		cfg.Connect(right, join)
		cfg.Connect(join, head)
		want = append(want, head, right, left, join, head)
		// An exit from the first arm must not interleave the two SCCs.
		at = left
	}

	var visits []int
	seen := make([]bool, len(cfg.Blocks))
	err := solveBlocks(t.Context(), cfg.Blocks, func(at int, schedule func(int)) error {
		visits = append(visits, at)
		if !seen[at] && schedule != nil {
			seen[at] = true
			for _, edge := range cfg.Blocks[at].Successors {
				schedule(edge.To)
			}
		}
		return nil
	})
	if err != nil || !slices.Equal(visits, want) {
		t.Fatalf("visits %v, want %v, err %v", visits, want, err)
	}
}

// +case=A region keeps isolated blocks and parallel edges, excluding exits to the suffix.
// +link=component://docs/compiler/analysis.md#数据流求解
func TestBlockRegionReader(t *testing.T) {
	blocks := []ir.BasicBlock{
		{Successors: []ir.FlowEdge{{To: 3}, {To: 3}, {To: 5}}},
		{Successors: []ir.FlowEdge{{To: 2}, {To: 3}}},
		{Successors: []ir.FlowEdge{{To: 5}}},
	}
	region := blockRegion{first: 2, blocks: blocks}
	if got := slices.Collect(region.Nodes()); !slices.Equal(got, []int{0, 1, 2}) {
		t.Fatal(got)
	}
	if got := slices.Collect(region.Outgoing(0)); !slices.Equal(got, []blockEdge{{0, 1}, {0, 1}}) {
		t.Fatal(got)
	}
	if got := slices.Collect(region.Outgoing(2)); len(got) != 0 {
		t.Fatal(got)
	}
	region.active = []bool{false, true, false}
	if got := slices.Collect(region.Nodes()); !slices.Equal(got, []int{1}) {
		t.Fatal(got)
	}
	if got := slices.Collect(region.Outgoing(1)); !slices.Equal(got, []blockEdge{{1, 1}}) {
		t.Fatal(got)
	}
}
