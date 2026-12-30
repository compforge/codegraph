package engine

import (
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
)

// +case=Only a continuous call chain justifies retaining a bridge between seed documents.
func TestLocalDocumentPolicies(t *testing.T) {
	seeds := []Document{
		{Path: "a.go", Content: []byte("package p\nfunc A(){ B(); Leaf(); Split() }")},
		{Path: "c.go", Content: []byte("package p\nfunc C(){}")},
	}
	candidates := []Document{
		{Path: "b.go", Content: []byte("package p\nfunc B(){ C() }")},
		{Path: "leaf.go", Content: []byte("package p\nfunc Leaf(){}")},
		{Path: "caller.go", Content: []byte("package p\nfunc Caller(){ A() }")},
		{Path: "split.go", Content: []byte("package p\nfunc Split(){}\nfunc Other(){ C() }")},
		{Path: "unrelated.go", Content: []byte("package p\nfunc Unrelated(){}")},
	}
	for _, tc := range []struct {
		policy ExpansionPolicy
		want   []string
	}{
		{SeedsOnly, nil},
		{BetweenSeeds, []string{"b.go"}},
		{DirectDependencies, []string{"b.go", "leaf.go", "split.go"}},
		{DirectDependents, []string{"b.go", "caller.go", "split.go"}},
	} {
		t.Run(string(tc.policy), func(t *testing.T) {
			expansion := DocumentExpansion{Policy: tc.policy, Candidates: candidates, SourceKinds: []pkg.RelationKind{pkg.Calls}}
			g, r, err := AnalyzeLocal(t.Context(), "rev", seeds, expansion, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Added, tc.want) || len(r.Documents) != 2+len(tc.want) || !slices.Equal(g.Report().Documents, r.Documents) {
				t.Fatalf("got %v, additions %v", r.Documents, r.Added)
			}
			if tc.policy == SeedsOnly {
				if r.Exploration != nil {
					t.Fatal("seed-only build explored candidates")
				}
				return
			}
			if r.Exploration == nil || len(r.Exploration.Documents) != 7 {
				t.Fatalf("exploration: %+v", r.Exploration)
			}
			if _, ok := g.Document("unrelated.go"); ok {
				t.Fatal("unrelated candidate leaked into publication")
			}
			if tc.policy == BetweenSeeds {
				rows := query(t, g, `MATCH p=(:Function {name:'A'})-[:calls*1..2]->(:Function {name:'C'}) RETURN p`, nil)
				if len(rows) != 1 || len(rows[0]["p"].(pkg.Path).Relations) != 2 {
					t.Fatalf("final proof missing: %v", rows)
				}
			}
		})
	}
}

func TestLocalExpansionBounds(t *testing.T) {
	seeds := []Document{
		{Path: "a.go", Content: []byte("package p\nfunc A(){B()}")},
		{Path: "d.go", Content: []byte("package p\nfunc D(){}")},
	}
	candidates := []Document{
		{Path: "c.go", Content: []byte("package p\nfunc C(){D()}")},
		{Path: "b.go", Content: []byte("package p\nfunc B(){C()}")},
	}
	opts := DocumentExpansion{Policy: BetweenSeeds, Candidates: candidates}
	for _, hops := range []int{2, 3} {
		opts.MaxHops = hops
		_, r, err := AnalyzeLocal(t.Context(), "rev", seeds, opts, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if (hops == 2 && len(r.Added) != 0) || (hops == 3 && !slices.Equal(r.Added, []string{"b.go", "c.go"})) {
			t.Fatalf("%d: %v", hops, r.Added)
		}
	}
	if g, _, err := AnalyzeLocal(t.Context(), "rev", seeds, opts, Options{MaxDocuments: 3}); g != nil || !errors.Is(err, ErrBuildBudget) {
		t.Fatalf("budget: %v %v", g, err)
	}
	opts.Candidates = []Document{{Path: "a.go", Content: []byte("package other")}}
	if g, _, err := AnalyzeLocal(t.Context(), "rev", seeds, opts, Options{}); g != nil || !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("mixed snapshot: %v %v", g, err)
	}
}

func TestLocalSeedsAndGaps(t *testing.T) {
	seeds := []Document{{Path: "a.go", Content: []byte("package p\nfunc A(){ B() }")}, {Path: "c.go", Content: []byte("package p\nfunc C(){}")}}
	for _, opts := range []DocumentExpansion{
		{},
		{Policy: BetweenSeeds},
		{Policy: BetweenSeeds, Candidates: []Document{{Path: "b.go", Content: []byte("package p\nfunc B(){ C() }")}}, SourceKinds: []pkg.RelationKind{pkg.Reads}},
		{Policy: BetweenSeeds, Candidates: []Document{{Path: "b.go", Content: []byte("package p\nfunc B(){ C() }")}}, MaxHops: 1},
	} {
		g, r, err := AnalyzeLocal(t.Context(), "scope", seeds, opts, Options{})
		if err != nil || len(r.Added) != 0 || !slices.Equal(g.Report().Documents, []string{"a.go", "c.go"}) {
			t.Fatalf("seeds: %+v %v", r, err)
		}
	}
	for _, opts := range []DocumentExpansion{{Policy: "invalid"}, {Policy: BetweenSeeds, MaxAdded: -1}, {Policy: DirectDependents, MaxHops: 2}, {Policy: BetweenSeeds, SourceKinds: []pkg.RelationKind{pkg.LocatedIn}}} {
		if g, _, err := AnalyzeLocal(t.Context(), "scope", seeds, opts, Options{}); err == nil || g != nil {
			t.Fatal("invalid strategy accepted", opts)
		}
	}
}

// +case=One remaining slot cannot admit half a two-file bridge.
func TestLocalMaxAdded(t *testing.T) {
	seeds := []Document{
		{Path: "start.go", Content: []byte("package p\nfunc Start(){B(); X(); X()}")},
		{Path: "end.go", Content: []byte("package p\nfunc End(){}")},
	}
	candidates := []Document{
		{Path: "b.go", Content: []byte("package p\nfunc B(){C()}")},
		{Path: "c.go", Content: []byte("package p\nfunc C(){End()}")},
		{Path: "x.go", Content: []byte("package p\nfunc X(){End()}")},
	}
	for _, tc := range []struct {
		policy         ExpansionPolicy
		limit          int
		added, omitted []string
	}{
		{BetweenSeeds, 2, []string{"x.go"}, []string{"b.go", "c.go"}},
		{BetweenSeeds, 3, []string{"b.go", "c.go", "x.go"}, nil},
		{BetweenSeeds, 0, []string{"b.go", "c.go", "x.go"}, nil},
		{DirectDependencies, 1, []string{"b.go"}, []string{"x.go"}},
		{DirectDependents, 1, []string{"c.go"}, []string{"x.go"}},
	} {
		for range 2 {
			slices.Reverse(candidates)
			opts := DocumentExpansion{Policy: tc.policy, MaxAdded: tc.limit, Candidates: candidates, SourceKinds: []pkg.RelationKind{pkg.Calls}}
			if tc.policy == BetweenSeeds {
				opts.MaxHops = 3
			}
			g, r, err := AnalyzeLocal(t.Context(), "rev", seeds, opts, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Added, tc.added) || !slices.Equal(r.Omitted, tc.omitted) || len(r.Documents) != 2+len(tc.added) {
				t.Fatalf("%s cap %d: got added=%v omitted=%v documents=%v", tc.policy, tc.limit, r.Added, r.Omitted, r.Documents)
			}
			for _, d := range seeds {
				if _, ok := g.Document(d.Path); !ok {
					t.Fatal("lost seed", d.Path)
				}
			}
		}
	}
}

func TestSelectExpansionSharedFiles(t *testing.T) {
	paths := []graph.ExpansionPath{
		{Files: []string{"a"}, Hops: 2, Confidence: pkg.Constrained},
		{Files: []string{"b"}, Hops: 2, Confidence: pkg.Exact},
		{Files: []string{"b", "c"}, Hops: 3, Confidence: pkg.Exact},
	}
	added, omitted := selectExpansion(paths, 1)
	if !slices.Equal(added, []string{"b"}) || !slices.Equal(omitted, []string{"a", "c"}) {
		t.Fatal(added, omitted)
	}
	added, omitted = selectExpansion(paths, 3)
	if !slices.Equal(added, []string{"a", "b", "c"}) || len(omitted) > 0 {
		t.Fatal(added, omitted)
	}
}

// +case=Direct local expansion only spends the result budget on seed neighbors.
// +link=component://docs/analysis.md
func TestLocalDirectExpansionIgnoresUnrelatedEdges(t *testing.T) {
	seeds := []Document{{Path: "a.go", Content: []byte("package p\nfunc A(){ B() }")}}
	candidates := []Document{
		{Path: "b.go", Content: []byte("package p\nfunc B(){}")},
		{Path: "c.go", Content: []byte("package p\nfunc C(){ D() }")},
		{Path: "d.go", Content: []byte("package p\nfunc D(){}")},
	}
	_, report, err := AnalyzeLocal(t.Context(), "local", seeds, DocumentExpansion{
		Policy: DirectDependencies, Candidates: candidates, SourceKinds: []pkg.RelationKind{pkg.Calls},
	}, Options{MaxResultRows: 1})
	if err != nil || !slices.Equal(report.Added, []string{"b.go"}) {
		t.Fatalf("direct expansion: %+v, %v", report.Added, err)
	}
}

func TestLocalExpansionProofBudget(t *testing.T) {
	seeds := []Document{{Path: "a.go", Content: []byte("package p;func A(){B();B()}")}, {Path: "c.go", Content: []byte("package p;func C(){}")}}
	candidates := []Document{{Path: "b.go", Content: []byte("package p;func B(){C()}")}}
	for _, policy := range []ExpansionPolicy{DirectDependencies, BetweenSeeds} {
		for _, opts := range []Options{{MaxResultRows: 1}, {MaxResultBytes: 1}} {
			g, _, err := AnalyzeLocal(t.Context(), "budget", seeds, DocumentExpansion{Policy: policy, Candidates: candidates}, opts)
			if g != nil || !errors.Is(err, ErrQueryBudget) {
				t.Fatalf("%s: %v, %v", policy, g, err)
			}
		}
	}
}
