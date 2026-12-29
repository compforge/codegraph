// Command resources measures one explicit document batch in fresh processes.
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
	"runtime"
	"time"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
)

type sample struct {
	Stage     string `json:"stage"`
	Heap      uint64 `json:"heap_bytes"`
	Allocated uint64 `json:"allocated_bytes"`
}

type result struct {
	Level       cg.AnalysisLevel `json:"level"`
	Documents   int              `json:"documents"`
	SourceBytes int64            `json:"source_bytes"`
	Nodes       int              `json:"nodes"`
	Relations   int              `json:"relations"`
	BuildNS     int64            `json:"build_ns,omitempty"`
	PeakRSS     int64            `json:"peak_rss_bytes,omitempty"`
	Stages      []sample         `json:"stages,omitempty"`
	ExportDelta int64            `json:"export_heap_delta_bytes,omitempty"`
}

func main() {
	root := flag.String("root", ".", "directory containing the files listed on stdin")
	level := flag.String("level", "", "O0, O1 or O2 (default all)")
	mode := flag.String("worker", "", "internal measurement mode")
	flag.Parse()
	log.SetFlags(0)
	if err := run(context.Background(), *root, cg.AnalysisLevel(*level), *mode); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, root string, level cg.AnalysisLevel, mode string) error {
	levels := []cg.AnalysisLevel{cg.O0, cg.O1, cg.O2}
	switch level {
	case cg.O0, cg.O1, cg.O2:
		levels = []cg.AnalysisLevel{level}
	case "":
	default:
		return fmt.Errorf("unknown analysis level %q", level)
	}
	out := json.NewEncoder(os.Stdout)
	if mode != "" {
		if level == "" || (mode != "build" && mode != "heap") {
			return fmt.Errorf("invalid worker configuration")
		}
		docs, err := readDocuments(root, os.Stdin)
		if err != nil {
			return err
		}
		r, err := measure(ctx, docs, level, mode == "heap")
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
	for _, l := range levels {
		worker := func(mode string) (result, error) {
			cmd := exec.CommandContext(ctx, exe, "-root", root, "-level", string(l), "-worker", mode)
			cmd.Stdin, cmd.Stderr = bytes.NewReader(paths), os.Stderr
			data, err := cmd.Output()
			if err != nil {
				return result{}, fmt.Errorf("%s %s: %w", l, mode, err)
			}
			var r result
			err = json.Unmarshal(data, &r)
			return r, err
		}
		build, err := worker("build")
		if err != nil {
			return err
		}
		heap, err := worker("heap")
		if err != nil {
			return err
		}
		if build.Documents != heap.Documents || build.SourceBytes != heap.SourceBytes || build.Nodes != heap.Nodes || build.Relations != heap.Relations {
			return fmt.Errorf("%s: input or graph counts changed between runs", l)
		}
		build.Stages, build.ExportDelta = heap.Stages, heap.ExportDelta
		if err := out.Encode(build); err != nil {
			return err
		}
	}
	return nil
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

// +spec=Forced collections and exported copies never affect the timed build.
// Keep the graph live across both final samples so the delta measures the
// cost of holding the exported slices alongside the graph.
// +link=component://docs/verifier/resources.md
func measure(ctx context.Context, docs []cg.Document, level cg.AnalysisLevel, profile bool) (result, error) {
	r := result{Level: level, Documents: len(docs)}
	for _, d := range docs {
		r.SourceBytes += int64(len(d.Content))
	}
	opts := cg.Options{Level: level, MaxDocuments: len(docs), MaxSourceBytes: r.SourceBytes,
		Resources: cg.ResourcePolicy{MaxNodes: 1_000_000, MaxRelations: 4_000_000, MaxEvidence: 4_000_000}}
	var last uint64
	record := func(stage string) {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		var allocated uint64
		if last != 0 {
			allocated = m.TotalAlloc - last
		}
		r.Stages = append(r.Stages, sample{stage, m.HeapAlloc, allocated})
		last = m.TotalAlloc
	}
	if profile {
		ctx = pipeline.WithStageObserver(ctx, record)
		record("input")
	}
	start := time.Now()
	g, report, err := cg.Analyze(ctx, "resources", docs, opts)
	elapsed := time.Since(start)
	if err != nil {
		return result{}, err
	}
	if report.Materials.Accepted != len(docs) {
		return result{}, fmt.Errorf("accepted %d of %d documents", report.Materials.Accepted, len(docs))
	}
	r.Nodes, r.Relations = report.Nodes, report.Relations
	if !profile {
		r.BuildNS = elapsed.Nanoseconds()
		r.PeakRSS = peakRSS()
		return r, nil
	}
	record("graph")
	export := []any{g.Nodes(), g.Relations(), g.SymbolIDs(), g.DocumentDependencies(), g.DirectoryDependencies()}
	record("export")
	runtime.KeepAlive(export)
	runtime.KeepAlive(g)
	n := len(r.Stages)
	r.ExportDelta = int64(r.Stages[n-1].Heap) - int64(r.Stages[n-2].Heap)
	return r, nil
}
