package main

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=O0 skips dispatch. Only the heap run collects stages and exports.
// +link=component://docs/verifier/resources.md
func TestBuildAndHeap(t *testing.T) {
	docs := []cg.Document{{Path: "example.go", Content: []byte("package example\nfunc A(){B()}\nfunc B(){}")}}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		build, err := measure(t.Context(), docs, level, "direct", false)
		if err != nil || len(build.Stages) != 0 || build.BuildNS <= 0 {
			t.Fatal(level, build, err)
		}
		heap, err := measure(t.Context(), docs, level, "direct", true)
		if err != nil || heap.BuildNS != 0 || heap.PeakRSS != 0 || heap.Nodes != build.Nodes || heap.Relations != build.Relations {
			t.Fatal(level, heap, err)
		}
		var stages []string
		for _, s := range heap.Stages {
			stages = append(stages, s.Stage)
		}
		if len(stages) < 6 || stages[0] != "input" || !slices.Equal(stages[len(stages)-5:], []string{"emit index", "selection", "emission", "graph", "export"}) || slices.Contains(stages, "call resolution") != (level != analysis.O0) {
			t.Fatal(level, stages)
		}
	}
}

// +case=The first publication sees a caller before its target arrives. Compare the complete graph at each level.
// +link=component://docs/verifier/resources.md
func TestStreamPublications(t *testing.T) {
	docs := []cg.Document{
		{Path: "b.go", Content: []byte("package example\nfunc B(){}")},
		{Path: "a.go", Content: []byte("package example\nfunc A(){B()}")},
	}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			build, err := measure(t.Context(), docs, level, "stream", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(build.Stages) != 0 || build.Digest != "" || build.Allocated != 0 || len(build.Batches) != 2 || build.Batches[0].Heap != 0 {
				t.Fatal(build)
			}
			heap, err := measure(t.Context(), docs, level, "stream", true)
			if err != nil {
				t.Fatal(err)
			}
			if heap.BuildNS != 0 || heap.PeakRSS != 0 || len(heap.Batches) != 2 || heap.Batches[0].ElapsedNS != 0 {
				t.Fatal(heap)
			}
			r, err := combine(build, heap)
			if err != nil {
				t.Fatal(err)
			}
			var prev publication
			for i, b := range r.Batches {
				if b.Documents != i+1 || b.Heap == 0 || b.ElapsedNS <= prev.ElapsedNS || b.ElapsedNS > r.BuildNS || b.Allocated <= prev.Allocated || b.Allocated > r.Allocated {
					t.Fatalf("batch %d: %+v", i+1, b)
				}
				prev = b
			}
			var stages []string
			batch := 1
			for _, s := range r.Stages {
				if s.Stage == "published" {
					if s.Batch != batch || s.Heap != r.Batches[batch-1].Heap {
						t.Fatalf("unexpected publication %+v", s)
					}
					batch++
				}
				switch s.Stage {
				case "input", "extraction", "published", "session", "graph", "export":
					stages = append(stages, s.Stage)
				}
			}
			if !slices.Equal(stages, []string{"input", "extraction", "published", "extraction", "published", "session", "graph", "export"}) {
				t.Fatal(stages)
			}
			direct, err := measure(t.Context(), docs, level, "direct", true)
			if err != nil {
				t.Fatal(err)
			}
			if r.Digest == "" || r.Digest != direct.Digest {
				t.Fatalf("stream %q, direct %q", r.Digest, direct.Digest)
			}
		})
	}
}

func TestMismatchedPublications(t *testing.T) {
	build := result{Batches: []publication{{Documents: 1}, {Documents: 3}}}
	for _, batches := range [][]publication{{{Documents: 3}}, {{Documents: 2}, {Documents: 3}}} {
		if _, err := combine(build, result{Batches: batches}); err == nil {
			t.Fatalf("merged mismatched batches %+v", batches)
		}
	}
}

func TestMissingInput(t *testing.T) {
	if _, err := readDocuments(t.TempDir(), strings.NewReader("missing.go\n")); err == nil {
		t.Fatal("missing input accepted")
	}
}

// +case=Renaming a declaration changes the exported graph without changing its size.
func TestGraphDigest(t *testing.T) {
	analyze := func(name string) result {
		docs := []cg.Document{{Path: "example.go", Content: []byte("package example\nfunc " + name + "(){}")}}
		r, err := measure(t.Context(), docs, analysis.O0, "direct", true)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a, b := analyze("A"), analyze("B")
	if a.Nodes != b.Nodes || a.Relations != b.Relations || a.Digest == b.Digest {
		t.Fatalf("unexpected graph comparison: %+v and %+v", a, b)
	}
}
