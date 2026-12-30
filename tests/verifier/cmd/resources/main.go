// Command resources measures direct and streamed analysis of explicit documents in fresh processes.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

type sample struct {
	Batch     int    `json:"batch,omitempty"`
	Stage     string `json:"stage"`
	Heap      uint64 `json:"heap_bytes"`
	Allocated uint64 `json:"allocated_bytes"`
}

type publication struct {
	Documents int    `json:"documents"`
	ElapsedNS int64  `json:"elapsed_ns,omitempty"`
	Heap      uint64 `json:"heap_bytes,omitempty"`
	Allocated uint64 `json:"allocated_bytes,omitempty"`
}

type result struct {
	Mode        string         `json:"mode"`
	Digest      string         `json:"graph_sha256,omitempty"`
	Batches     []publication  `json:"batches,omitempty"`
	Allocated   uint64         `json:"allocated_bytes,omitempty"`
	Level       analysis.Level `json:"level"`
	Documents   int            `json:"documents"`
	SourceBytes int64          `json:"source_bytes"`
	Nodes       int            `json:"nodes"`
	Relations   int            `json:"relations"`
	BuildNS     int64          `json:"build_ns,omitempty"`
	PeakRSS     int64          `json:"peak_rss_bytes,omitempty"`
	Stages      []sample       `json:"stages,omitempty"`
	ExportDelta int64          `json:"export_heap_delta_bytes,omitempty"`
}

func main() {
	root := flag.String("root", ".", "directory containing the files listed on stdin")
	level := flag.String("level", "", "O0, O1 or O2 (default all)")
	mode := flag.String("mode", "direct", "direct, stream or compare")
	worker := flag.String("worker", "", "internal measurement mode")
	flag.Parse()
	log.SetFlags(0)
	if err := run(context.Background(), *root, analysis.Level(*level), *mode, *worker); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, root string, level analysis.Level, mode, worker string) error {
	if mode != "direct" && mode != "stream" && (mode != "compare" || worker != "") {
		return fmt.Errorf("invalid resource mode %q", mode)
	}
	levels := []analysis.Level{analysis.O0, analysis.O1, analysis.O2}
	if level != "" {
		if err := level.Validate(); err != nil {
			return err
		}
		levels = []analysis.Level{level}
	}
	out := json.NewEncoder(os.Stdout)
	if worker != "" {
		if level == "" || (worker != "build" && worker != "heap") {
			return fmt.Errorf("invalid worker configuration")
		}
		docs, err := readDocuments(root, os.Stdin)
		if err != nil {
			return err
		}
		r, err := measure(ctx, docs, level, mode, worker == "heap")
		if err != nil {
			return err
		}
		return out.Encode(r)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	paths, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	modes := []string{mode}
	if mode == "compare" {
		modes = []string{"direct", "stream"}
	}
	for _, l := range levels {
		var results []result
		for _, m := range modes {
			r, err := runWorkers(ctx, exe, root, paths, l, m)
			if err != nil {
				return fmt.Errorf("%s %s: %w", l, m, err)
			}
			if len(results) > 0 && results[0].Digest != r.Digest {
				return fmt.Errorf("%s: direct and streamed graphs differ (%s vs %s)", l, results[0].Digest, r.Digest)
			}
			results = append(results, r)
		}
		for _, r := range results {
			if err := out.Encode(r); err != nil {
				return err
			}
		}
	}
	return nil
}

func runWorkers(ctx context.Context, exe, root string, paths []byte, level analysis.Level, mode string) (result, error) {
	worker := func(kind string) (result, error) {
		cmd := exec.CommandContext(ctx, exe, "-root", root, "-level", string(level), "-mode", mode, "-worker", kind)
		cmd.Stdin, cmd.Stderr = bytes.NewReader(paths), os.Stderr
		data, err := cmd.Output()
		if err != nil {
			return result{}, fmt.Errorf("%s: %w", kind, err)
		}
		var r result
		err = json.Unmarshal(data, &r)
		return r, err
	}
	build, err := worker("build")
	if err != nil {
		return result{}, err
	}
	heap, err := worker("heap")
	if err != nil {
		return result{}, err
	}
	return combine(build, heap)
}

// +spec=Only combine measurements from runs with the same publication boundaries.
// +link=component://docs/verifier/resources.md
func combine(build, heap result) (result, error) {
	if build.Documents != heap.Documents || build.SourceBytes != heap.SourceBytes || build.Nodes != heap.Nodes || build.Relations != heap.Relations || len(build.Batches) != len(heap.Batches) {
		return result{}, fmt.Errorf("input, graph or batch counts changed between runs")
	}
	for i, b := range build.Batches {
		if b.Documents != heap.Batches[i].Documents {
			return result{}, fmt.Errorf("batch %d changed between runs (%d vs %d documents)", i+1, b.Documents, heap.Batches[i].Documents)
		}
		heap.Batches[i].ElapsedNS = b.ElapsedNS
	}
	heap.BuildNS, heap.PeakRSS = build.BuildNS, build.PeakRSS
	return heap, nil
}

func readDocuments(dir string, paths io.Reader) ([]cg.Document, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var docs []cg.Document
	lines := bufio.NewScanner(paths)
	for lines.Scan() {
		name := lines.Text()
		data, err := root.ReadFile(name)
		if err != nil {
			return nil, err
		}
		docs = append(docs, cg.Document{Path: name, Content: data})
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return nil, fmt.Errorf("expected relative document paths on stdin")
	}
	return docs, nil
}
