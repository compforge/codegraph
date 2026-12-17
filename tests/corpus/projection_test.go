package corpus_test

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
)

type levelWork struct {
	Uses      int `json:"uses"`
	TypeSteps int `json:"typeSteps"`
	FlowSteps int `json:"flowSteps"`
	Nodes     int `json:"nodes"`
	Relations int `json:"relations"`
}

func work(r cg.BuildReport) levelWork {
	return levelWork{Uses: r.Analysis.Uses, TypeSteps: r.Analysis.TypeSteps, FlowSteps: r.Analysis.FlowSteps, Nodes: r.Nodes, Relations: r.Relations}
}

type projectionReport struct {
	Levels               map[cg.AnalysisLevel]levelWork `json:"levels"`
	MatchedDocumentPairs int                            `json:"matchedDocumentPairs"`
	MatchedRelations     int                            `json:"matchedRelations"`
	FullNodes            int                            `json:"fullNodes"`
	Nodes                int                            `json:"nodes"`
	Total                int                            `json:"total"`
	Retained             int                            `json:"retained"`
}

// Initializer ownership can move to an enclosing callable. Match the actual
// use site and declaration target, preserving kind and confidence.
type dependencySite struct {
	Site       site
	Target     string
	Kind       cg.RelationKind
	Confidence cg.Confidence
}

func crossFileRelations(nodes []cg.Node, relations []cg.Relation) map[string]cg.Relation {
	paths := map[string]string{}
	for _, n := range nodes {
		if n.Location != nil {
			paths[n.ID] = n.Location.Path
		}
	}
	uses := map[string]cg.Relation{}
	for _, r := range relations {
		if !r.Kind.IsDependency() {
			continue
		}
		source := paths[r.Source]
		if source == "" {
			source = r.Location.Path
		}
		if target := paths[r.Target]; source != "" && target != "" && target != source {
			uses[r.ID] = r
		}
	}
	return uses
}

func crossFileUses(edges map[string]cg.Relation) map[dependencySite]bool {
	uses := make(map[dependencySite]bool, len(edges))
	for _, r := range edges {
		switch r.Kind {
		case cg.Uses, cg.Calls, cg.Reads, cg.Writes, cg.UsesType:
			uses[dependencySite{location(r.Location), r.Target, r.Kind, r.Confidence}] = true
		}
	}
	return uses
}

func buildFacts(ctx context.Context, opts cg.Options, snapshot string, facts []cg.Facts) (*cg.Graph, cg.BuildReport, error) {
	b, err := cg.NewBuilder(snapshot, opts)
	if err != nil {
		return nil, cg.BuildReport{}, err
	}
	if err = b.Add(facts...); err != nil {
		return nil, cg.BuildReport{}, err
	}
	return b.Build(ctx)
}

// +spec=With identical inputs and admission, O1 must preserve
// both endpoints, occurrence identity, confidence and evidence. A projection
// with a different admission policy is measured separately.
func measureProjection(ctx context.Context, opts cg.Options, snapshot string, a observed) (*projectionReport, error) {
	want := crossFileRelations(a.Nodes, a.Relations)
	opts.Level = cg.O1
	cross, report, err := buildFacts(ctx, opts, snapshot, a.Facts)
	if err != nil {
		return nil, err
	}
	got := crossFileRelations(cross.Nodes(), cross.Relations())
	for id, edge := range want {
		if !reflect.DeepEqual(got[id], edge) {
			return nil, fmt.Errorf("O1 changed %s at %s:%d: want %+v, got %+v", id, edge.Location.Path, edge.Location.Line, edge, got[id])
		}
	}
	if len(got) != len(want) {
		return nil, fmt.Errorf("O1 introduced %d additional cross-file relations", len(got)-len(want))
	}
	// Document reachability also depends on resolved imports that have no symbol use.
	edges, err := observeDependencies(ctx, cross)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(edges, a.Dependencies) {
		for i, edge := range edges {
			if i >= len(a.Dependencies) || edge != a.Dependencies[i] {
				return nil, fmt.Errorf("O1 changed ordered depends_on pairs at index %d: got %+v", i, edge)
			}
		}
		return nil, fmt.Errorf("O1 missing depends_on pair %+v", a.Dependencies[len(edges)])
	}
	documents := make(map[string]bool, len(a.Report.Documents))
	for _, path := range a.Report.Documents {
		documents[cg.DocumentID(path)] = true
	}
	documentPairs := 0
	for _, edge := range edges {
		if documents[edge.Source] {
			documentPairs++
		}
	}
	opts.Level = cg.O2
	opts.Admission = cg.AnalysisAdmission()
	// Hold materials constant to isolate symbol publication from file exclusions.
	opts.Admission.ParseTags = nil
	opts.Admission.ExcludedTags = nil
	g, r, err := buildFacts(ctx, opts, snapshot, a.Facts)
	if err != nil {
		return nil, err
	}
	full := crossFileUses(want)
	selected := crossFileUses(crossFileRelations(g.Nodes(), g.Relations()))
	p := &projectionReport{
		Levels:               map[cg.AnalysisLevel]levelWork{a.Report.Analysis.Level: work(a.Report), report.Analysis.Level: work(report)},
		MatchedDocumentPairs: documentPairs,
		MatchedRelations:     len(want), FullNodes: len(a.Nodes), Nodes: r.Nodes, Total: len(full),
	}
	for k := range full {
		if selected[k] {
			p.Retained++
		}
	}
	return p, nil
}

// +case=Reassigning a local initializer's dependencies to a function preserves cross-file uses, including a primitive property.
func TestImpactProjection(t *testing.T) {
	ctx := context.Background()
	docs := []cg.Document{
		{Path: "model.ts", Content: []byte(`export interface Item { label:string }
export function load():Item {throw 0}`)},
		{Path: "view.ts", Content: []byte(`import {load} from "./model"
export function render(){ const row=load(); const text=row.label; return text }`)},
	}
	a, err := observe(ctx, "", "sites", docs)
	if err != nil {
		t.Fatal(err)
	}
	p, err := measureProjection(ctx, corpusOptions(""), "sites", a)
	if err != nil {
		t.Fatal(err)
	}
	if p.Levels[cg.O2].Nodes != p.FullNodes || p.Levels[cg.O1].Nodes == 0 || p.MatchedDocumentPairs != 1 || p.MatchedRelations != 2 || p.Total != 2 || p.Retained != p.Total || p.Nodes >= p.FullNodes {
		t.Fatalf("projection: %+v", p)
	}
}
