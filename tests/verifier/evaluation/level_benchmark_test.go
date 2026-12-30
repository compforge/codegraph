package evaluation_test

import (
	"os"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Compare compilation and publication over one set of detached facts.
// Exclude archive loading, parsing, oracle generation and query execution.
func BenchmarkAnalysisLevels(b *testing.B) {
	if *corpusNames != "doctor" {
		b.Skip("requires -corpus=doctor")
	}
	repos, err := repositories(os.DirFS(projectsDir))
	if err != nil {
		b.Fatal(err)
	}
	var repo repository
	for _, r := range repos {
		if r.Name == "doctor" {
			repo = r
			break
		}
	}
	if repo.Name == "" {
		b.Fatal("doctor missing from corpus")
	}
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
	var facts []cg.Facts
	for _, doc := range docs {
		f, err := extractor.Extract(ctx, doc)
		if err != nil {
			b.Fatal(err)
		}
		facts = append(facts, f)
	}
	opts.Imports = workspaceResolution(entries, facts)
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		b.Run(string(level), func(b *testing.B) {
			config := opts
			config.Level = level
			b.ReportAllocs()
			var analysisNS int64
			for b.Loop() {
				_, r, err := buildFacts(ctx, config, repo.Commit, facts)
				if err != nil {
					b.Fatal(err)
				}
				analysisNS += r.Analysis.Duration.Nanoseconds()
			}
			b.ReportMetric(float64(analysisNS)/float64(b.N), "analysis-ns/op")
		})
	}
	b.Run("SupplementO1", func(b *testing.B) {
		config := opts
		config.Level = analysis.O1
		last := len(facts) - 1
		if last < 1 {
			b.Fatal("supplement needs an initial document and an addition")
		}
		b.ReportAllocs()
		var analysisNS int64
		for b.Loop() {
			b.StopTimer()
			builder, err := cg.NewBatch(repo.Commit, config)
			if err != nil {
				b.Fatal(err)
			}
			if err := builder.Add(facts[:last]...); err != nil {
				b.Fatal(err)
			}
			if _, _, err := builder.Analyze(ctx); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			if err := builder.Add(facts[last]); err != nil {
				b.Fatal(err)
			}
			_, r, err := builder.Analyze(ctx)
			if err != nil {
				b.Fatal(err)
			}
			analysisNS += r.Analysis.Duration.Nanoseconds()
		}
		b.ReportMetric(float64(analysisNS)/float64(b.N), "analysis-ns/op")
	})
}
