package main

import (
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=O0 skips dispatch. Only the heap run collects stages and exports.
// +link=component://docs/verifier/resources.md
func TestBuildAndHeap(t *testing.T) {
	docs := []cg.Document{{Path: "example.go", Content: []byte("package example\nfunc A(){B()}\nfunc B(){}")}}
	for _, level := range []cg.AnalysisLevel{cg.O0, cg.O1, cg.O2} {
		build, err := measure(t.Context(), docs, level, false)
		if err != nil || len(build.Stages) != 0 || build.BuildNS <= 0 {
			t.Fatal(level, build, err)
		}
		heap, err := measure(t.Context(), docs, level, true)
		if err != nil || heap.BuildNS != 0 || heap.PeakRSS != 0 || heap.Nodes != build.Nodes || heap.Relations != build.Relations {
			t.Fatal(level, heap, err)
		}
		var stages []string
		for _, s := range heap.Stages {
			stages = append(stages, s.Stage)
		}
		if len(stages) < 6 || stages[0] != "input" || !slices.Equal(stages[len(stages)-5:], []string{"emit index", "selection", "emission", "graph", "export"}) || slices.Contains(stages, "call resolution") != (level != cg.O0) {
			t.Fatal(level, stages)
		}
	}
}
