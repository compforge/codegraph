package evaluation_test

import (
	"testing"
	"time"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/codegraph/tests/verifier/internal/graphdigest"
)

// +case=Compare levels on the same detached facts and workspace resolution.
// +link=component://docs/verifier/corpus.md#分析级别与增量补料基准
func BenchmarkAnalysisLevels(b *testing.B) {
	if *corpusNames == "" {
		b.Skip("select TypeScript projects with -corpus=doctor,pi")
	}
	for _, repo := range selectedRepositories(b) {
		b.Run(repo.Name, func(b *testing.B) {
			if repo.Language != "typescript" {
				b.Skip("requires a TypeScript profile")
			}
			benchmarkRepository(b, repo)
		})
	}
}

func typeScriptInputs(b testing.TB, repo repository) ([]cg.Document, []cg.Facts, cg.Options) {
	b.Helper()
	ctx, root := b.Context(), b.TempDir()
	if err := prepare(ctx, repo, root); err != nil {
		b.Fatal(err)
	}
	profile := repo.file("profile.json")
	o, docs, metadata, err := loadTypeScriptOracle(ctx, root, profile)
	if err != nil {
		b.Fatal(err)
	}
	_, entries, err := workspaceEntries(root, profile, docs, metadata.WorkspacePaths)
	if err != nil {
		b.Fatal(err)
	}
	opts := corpusOptions(o.Module)
	extractor, err := cg.NewBatch(repo.Commit, opts)
	if err != nil {
		b.Fatal(err)
	}
	facts := make([]cg.Facts, len(docs))
	for i, doc := range docs {
		facts[i], err = extractor.Extract(ctx, doc)
		if err != nil {
			b.Fatalf("extract %s: %v", doc.Path, err)
		}
	}
	opts.Imports = workspaceResolution(entries, facts)
	return docs, facts, opts
}

func benchmarkRepository(b *testing.B, repo repository) {
	_, facts, opts := typeScriptInputs(b, repo)
	var fullO1 string
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		b.Run(string(level), func(b *testing.B) {
			config := opts
			config.Level = level
			digest := benchmarkBuild(b, repo.Commit, len(facts), func() (*cg.Graph, analysis.GraphReport, error) {
				return buildFacts(b.Context(), config, repo.Commit, facts)
			})
			if level == analysis.O1 {
				fullO1 = digest
			}
		})
	}
	b.Run("SupplementO1", func(b *testing.B) {
		if len(facts) < 2 {
			b.Fatal("supplement needs an initial document and an addition")
		}
		b.Logf("supplement=%s", facts[len(facts)-1].Path)
		config := opts
		config.Level = analysis.O1
		digest := benchmarkBuild(b, repo.Commit, len(facts), func() (*cg.Graph, analysis.GraphReport, error) {
			b.StopTimer()
			builder, err := cg.NewBatch(repo.Commit, config)
			if err != nil {
				b.Fatal(err)
			}
			last := len(facts) - 1
			if err := builder.Add(facts[:last]...); err != nil {
				b.Fatal(err)
			}
			if _, _, err := builder.Analyze(b.Context()); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			if err := builder.Add(facts[last]); err != nil {
				b.Fatal(err)
			}
			return builder.Analyze(b.Context())
		})
		// A filter may select the supplement alone.
		if fullO1 != "" && digest != fullO1 {
			b.Fatalf("supplement digest %s differs from full O1 %s", digest, fullO1)
		}
	})
}

func benchmarkBuild(b *testing.B, snapshot string, documents int, build func() (*cg.Graph, analysis.GraphReport, error)) string {
	var elapsed time.Duration
	var flowSteps, typeSteps int64
	var g *cg.Graph
	var r analysis.GraphReport
	b.ReportAllocs()
	for b.Loop() {
		var err error
		g, r, err = build()
		if err != nil {
			b.Fatal(err)
		}
		elapsed += r.Analysis.Duration
		flowSteps += int64(r.Analysis.FlowSteps)
		typeSteps += int64(r.Analysis.TypeSteps)
	}
	// Loop stops the timer before exporting the last graph for comparison.
	if r.Materials.Accepted != documents {
		b.Fatalf("accepted %d of %d documents", r.Materials.Accepted, documents)
	}
	b.ReportMetric(float64(elapsed.Nanoseconds())/float64(b.N), "analysis-ns/op")
	b.ReportMetric(float64(flowSteps)/float64(b.N), "flow-steps/op")
	b.ReportMetric(float64(typeSteps)/float64(b.N), "type-steps/op")
	b.ReportMetric(float64(r.Nodes), "nodes/op")
	b.ReportMetric(float64(r.Relations), "relations/op")
	b.ReportMetric(float64(len(r.Diagnostics)), "diagnostics/op")
	digest, err := graphdigest.Capture(g).Digest(r)
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("commit=%s documents=%d digest=%s", snapshot, documents, digest)
	return digest
}
