package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"runtime"
	"time"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/pkg/analysis"
)

type documents map[string]cg.Document

func (docs documents) ReadDocument(_ context.Context, path string) (cg.Document, error) {
	d, ok := docs[path]
	if !ok {
		return cg.Document{}, fmt.Errorf("unknown document %q", path)
	}
	return d, nil
}

func newSession(docs []cg.Document, opts cg.Options) (*cg.Session, error) {
	snapshot := analysis.Snapshot{ID: "resources", Documents: make([]string, len(docs))}
	source := make(documents, len(docs))
	for i, d := range docs {
		snapshot.Documents[i] = d.Path
		source[d.Path] = d
	}
	return cg.NewSession(snapshot, source, opts)
}

type measurement struct {
	result
	profile        bool
	start          time.Time
	baseline, last uint64
}

func (m *measurement) stage(stage string) {
	batch := 0
	if m.Mode == "stream" {
		batch = len(m.Batches) + 1
	}
	m.record(stage, batch)
}

func (m *measurement) record(stage string, batch int) {
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	if m.last == 0 {
		m.baseline, m.last = stats.TotalAlloc, stats.TotalAlloc
	}
	m.Stages = append(m.Stages, sample{Batch: batch, Stage: stage, Heap: stats.HeapAlloc, Allocated: stats.TotalAlloc - m.last})
	m.last = stats.TotalAlloc
}

// Keep only scalar measurements so previous publications can be collected.
func (m *measurement) publish(_ *cg.Graph, r analysis.Report) {
	b := publication{Documents: len(r.Documents)}
	if m.profile {
		m.stage("published")
		b.Heap = m.Stages[len(m.Stages)-1].Heap
		b.Allocated = m.last - m.baseline
	} else {
		b.ElapsedNS = time.Since(m.start).Nanoseconds()
	}
	m.Batches = append(m.Batches, b)
}

// +spec=Forced collections and exported copies never affect the timed build.
// +link=component://docs/verifier/resources.md
func measure(ctx context.Context, docs []cg.Document, level analysis.Level, mode string, profile bool) (result, error) {
	m := measurement{profile: profile, result: result{Mode: mode, Level: level, Documents: len(docs)}}
	for _, d := range docs {
		m.SourceBytes += int64(len(d.Content))
	}
	opts := cg.Options{Level: level, MaxDocuments: len(docs), MaxSourceBytes: m.SourceBytes,
		Resources: cg.ResourcePolicy{MaxNodes: 1_000_000, MaxRelations: 4_000_000, MaxEvidence: 4_000_000}}
	var session *cg.Session
	if mode == "stream" {
		var err error
		session, err = newSession(docs, opts)
		if err != nil {
			return result{}, err
		}
	}
	if profile {
		ctx = pipeline.WithStageObserver(ctx, m.stage)
		m.record("input", 0)
	}
	g, err := m.analyze(ctx, docs, opts, session)
	if err != nil {
		return result{}, err
	}
	if !profile {
		return m.result, nil
	}

	m.record("graph", 0)
	m.Allocated = m.last - m.baseline
	export := []any{g.Nodes(), g.Relations(), g.SymbolIDs(), g.DocumentDependencies(), g.DirectoryDependencies()}
	m.record("export", 0)
	n := len(m.Stages)
	m.ExportDelta = int64(m.Stages[n-1].Heap) - int64(m.Stages[n-2].Heap)

	// Hash the measured exports after sampling. Execution statistics vary by run.
	report := g.Report()
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for _, v := range append(export, report.Documents, report.Diagnostics, report.Remarks) {
		if err := enc.Encode(v); err != nil {
			return result{}, err
		}
	}
	m.Digest = fmt.Sprintf("%x", hash.Sum(nil))
	return m.result, nil
}

func (m *measurement) analyze(ctx context.Context, docs []cg.Document, opts cg.Options, s *cg.Session) (*cg.Graph, error) {
	var g *cg.Graph
	var report analysis.GraphReport
	var err error
	if s != nil {
		defer s.Release()
	}
	m.start = time.Now()
	if s == nil {
		g, report, err = cg.Analyze(ctx, "resources", docs, opts)
	} else {
		var r analysis.Report
		g, r, err = s.Stream(ctx, analysis.Request{Goal: analysis.All, Level: m.Level}, m.publish)
		if err == nil && r.Status != analysis.Complete {
			return nil, fmt.Errorf("incomplete stream: %s (%d pending)", r.Status, len(r.Pending))
		}
		report = r.GraphReport
	}
	elapsed := time.Since(m.start)
	if err != nil {
		return nil, err
	}
	if report.Materials.Accepted != m.Documents {
		return nil, fmt.Errorf("accepted %d of %d documents", report.Materials.Accepted, m.Documents)
	}
	m.Nodes, m.Relations = report.Nodes, report.Relations
	if !m.profile {
		m.BuildNS = elapsed.Nanoseconds()
		m.PeakRSS = peakRSS()
	} else if s != nil {
		m.record("session", 0)
	}
	return g, nil
}
