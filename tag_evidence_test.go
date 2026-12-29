package codegraph_test

import (
	"context"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=The same four signals decide custom tags on documents and directories.
func TestMaterialTagSignals(t *testing.T) {
	for _, kind := range []cg.NodeKind{cg.DirectoryNodeKind, cg.DocumentNodeKind} {
		for _, tc := range []struct {
			name    string
			signals []cg.TagSignal
			want    cg.TagDecision
		}{
			{"confirm", []cg.TagSignal{cg.Confirm, cg.Oppose}, cg.TagYes},
			{"veto", []cg.TagSignal{cg.Veto, cg.Support}, cg.TagNo},
			{"conflict", []cg.TagSignal{cg.Veto, cg.Confirm}, cg.TagUndecided},
			{"support", []cg.TagSignal{cg.Support}, cg.TagYes},
			{"oppose", []cg.TagSignal{cg.Oppose}, cg.TagNo},
			{"both soft", []cg.TagSignal{cg.Oppose, cg.Support}, cg.TagUndecided},
		} {
			t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
				const tag cg.Tag = "api_example"
				rule := cg.TagRule{Name: tag, Kind: kind, Pattern: "^examples$", Observe: func(cg.TagMaterial) []cg.TagEvidence {
					var result []cg.TagEvidence
					for _, signal := range tc.signals {
						result = append(result, cg.TagEvidence{Signal: signal, Reason: "fixture"})
					}
					return result
				}, Resolve: func(ev []cg.TagEvidence) cg.TagDecision {
					if len(ev) == 1 {
						if ev[0].Signal == cg.Support {
							return cg.TagYes
						}
						if ev[0].Signal == cg.Oppose {
							return cg.TagNo
						}
					}
					return cg.TagUndecided
				}}
				m, err := cg.NewTagMatcher([]cg.TagRule{rule})
				if err != nil {
					t.Fatal(err)
				}
				got, e := m.Decision(cg.TagMaterial{Kind: kind, Path: "examples"}, tag)
				if got != tc.want || len(e) != len(tc.signals) {
					t.Fatalf("%v %v", got, e)
				}
				directory := slices.Contains(m.DirectoryTags("examples"), tag)
				document := slices.Contains(m.DocumentTags(cg.Document{Path: "examples"}), tag)
				if directory != (got == cg.TagYes && kind == cg.DirectoryNodeKind) || document != (got == cg.TagYes && kind == cg.DocumentNodeKind) {
					t.Fatalf("directory %v document %v", directory, document)
				}
			})
		}
	}
}

func TestTargetDirectoryEvidenceInBuild(t *testing.T) {
	docs := []cg.Document{
		{Path: "cli/src/infra/target/index.ts", Content: []byte("export const x = 1")},
		{Path: "crate/Cargo.toml"}, {Path: "crate/target/debug/.fingerprint/item"},
		{Path: "java/pom.xml"}, {Path: "java/target/classes/App.class"},
		{Path: "empty/Cargo.toml"}, {Path: "empty/target/README.md"},
	}
	m, err := cg.NewTagMatcher(nil)
	if err != nil {
		t.Fatal(err)
	}
	with := m.WithLookup(cg.SnapshotTagLookup(docs))
	g, _, err := cg.Analyze(context.Background(), "target-test", docs, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]bool{"cli/src/infra/target": false, "crate/target": true, "java/target": true, "empty/target": false} {
		node, ok := g.Directory(dir)
		if !ok || slices.Contains(node.Tags, cg.BuildOutputTag) != want || slices.Contains(with.DirectoryTags(dir), cg.BuildOutputTag) != want {
			t.Fatalf("%s: directory=%v found=%v", dir, node.Tags, ok)
		}
		d := cg.Document{Path: dir + "/index.ts"}
		if tag := with.ExcludedBy(d, []cg.Tag{cg.BuildOutputTag}); (tag != "") != want {
			t.Fatalf("%s: excluded by %s", dir, tag)
		}
		if slices.Contains(with.DocumentTags(d), cg.BuildOutputTag) || slices.Contains(m.DirectoryTags(dir), cg.BuildOutputTag) {
			t.Fatal(dir)
		}
	}
}
