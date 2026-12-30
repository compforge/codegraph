package evaluation_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

type levelWork struct {
	StageMicros int64 `json:"stageMicros"`
	Uses        int   `json:"uses"`
	TypeSteps   int   `json:"typeSteps"`
	FlowSteps   int   `json:"flowSteps"`
	Nodes       int   `json:"nodes"`
	Relations   int   `json:"relations"`
}

func work(r analysis.GraphReport) levelWork {
	return levelWork{StageMicros: (r.Analysis.Duration + r.Selection.Duration + r.Publication.Duration).Microseconds(), Uses: r.Analysis.Uses, TypeSteps: r.Analysis.TypeSteps, FlowSteps: r.Analysis.FlowSteps, Nodes: r.Nodes, Relations: r.Relations}
}

type projectionReport struct {
	Assessments           map[analysis.Level]assessment `json:"assessments"`
	Levels                map[analysis.Level]levelWork  `json:"levels"`
	MatchedDocumentPairs  int                           `json:"matchedDocumentPairs"`
	MatchedDirectoryPairs int                           `json:"matchedDirectoryPairs"`
	MatchedRelations      int                           `json:"matchedRelations"`
	FullNodes             int                           `json:"fullNodes"`
	Nodes                 int                           `json:"nodes"`
	Total                 int                           `json:"total"`
	Retained              int                           `json:"retained"`
}

// Initializer ownership can move to an enclosing callable. Match the actual
// use site and declaration target, preserving kind and confidence.
type dependencySite struct {
	Site       oracle.Site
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

// The public graph records lexical parents and captures independently of
// the selection algorithm. A removed binding cannot move to a sibling or
// skip over its direct parent, even if both callers use the same target.
func initializerOwners(full observed, nodes []cg.Node) map[string]string {
	retained := make(map[string]cg.NodeKind, len(nodes))
	for _, n := range nodes {
		retained[n.ID] = n.Kind
	}
	omitted := map[string]bool{}
	for _, n := range full.Nodes {
		if retained[n.ID] == "" && (n.Kind == cg.Variable || n.Kind == cg.Constant) {
			omitted[n.ID] = true
		}
	}
	parents := map[string]string{}
	for _, r := range full.Relations {
		if !omitted[r.Target] {
			continue
		}
		switch r.Kind {
		case cg.Encloses:
			switch retained[r.Source] {
			case cg.Function, cg.Method, cg.Constructor, cg.Variable, cg.Constant, cg.Property:
				parents[r.Target] = r.Source
			}
		case cg.Captures:
			delete(omitted, r.Target)
			delete(parents, r.Target)
		}
	}
	return parents
}

// +spec=Only an omitted local initializer may move to its direct owner.
// +link=component://docs/admission.md
func checkAdmission(full observed, want, got map[string]cg.Relation, nodes []cg.Node) error {
	owners := initializerOwners(full, nodes)
	type use struct {
		source, target string
		kind           cg.RelationKind
		at             cg.Location
	}
	published := make(map[use]cg.Relation, len(got))
	for _, r := range got {
		published[use{r.Source, r.Target, r.Kind, r.Location}] = r
	}
	for _, r := range want {
		source := r.Source
		if owner, ok := owners[source]; ok {
			source = owner
		}
		key := use{source, r.Target, r.Kind, r.Location}
		edge, ok := published[key]
		if !ok || (source == r.Source && edge.ID != r.ID) || edge.Confidence != r.Confidence || !reflect.DeepEqual(edge.Evidence, r.Evidence) {
			return fmt.Errorf("analysis admission changed %s at %s:%d:%d: expected source %s, original %+v, got %+v", r.Kind, r.Location.Path, r.Location.Line, r.Location.Column, source, r, edge)
		}
		delete(published, key)
	}
	if len(published) > 0 {
		return fmt.Errorf("analysis admission introduced %d cross-file relations", len(published))
	}
	return nil
}

// Both levels share the ordered depends_on query. Compare the actual pairs,
// including imports without a symbol use, independently of relation counts.
func checkDependencyPairs(label string, want, got []dependencyEdge) error {
	for i, edge := range got {
		if i >= len(want) {
			return fmt.Errorf("%s added depends_on pair %+v", label, edge)
		}
		if edge != want[i] {
			return fmt.Errorf("%s changed depends_on pair %d: want %+v, got %+v", label, i, want[i], edge)
		}
	}
	if len(got) < len(want) {
		return fmt.Errorf("%s missing depends_on pair %+v", label, want[len(got)])
	}
	return nil
}

func buildFacts(ctx context.Context, opts cg.Options, snapshot string, facts []cg.Facts) (*cg.Graph, analysis.GraphReport, error) {
	b, err := cg.NewBatch(snapshot, opts)
	if err != nil {
		return nil, analysis.GraphReport{}, err
	}
	if err = b.Add(facts...); err != nil {
		return nil, analysis.GraphReport{}, err
	}
	return b.Analyze(ctx)
}

// +spec=With identical inputs and admission, O1 must preserve
// both endpoints, occurrence identity, confidence and evidence. A projection
// with a different admission policy is measured separately.
func measureProjection(ctx context.Context, opts cg.Options, snapshot string, a observed, o *oracle.Snapshot) (*projectionReport, error) {
	want := crossFileRelations(a.Nodes, a.Relations)
	// Score the graphs built for each level. Projection parity alone cannot
	// identify a target missed by both builds.
	opts.Level = analysis.O0
	structure, structureReport, err := buildFacts(ctx, opts, snapshot, a.Facts)
	if err != nil {
		return nil, err
	}
	structureScore := assess(analysis.O0, evaluate(o, observed{Nodes: structure.Nodes(), Report: structureReport}))
	opts.Level = analysis.O1
	cross, report, err := buildFacts(ctx, opts, snapshot, a.Facts)
	if err != nil {
		return nil, err
	}
	crossGraph := observed{Nodes: cross.Nodes(), Relations: cross.Relations(), Facts: a.Facts, Report: report}
	got := crossFileRelations(crossGraph.Nodes, crossGraph.Relations)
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
	if err := checkDependencyPairs("O1", a.Dependencies, edges); err != nil {
		return nil, err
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
	opts.Level = analysis.O2
	opts.Admission = cg.AnalysisAdmission()
	// Hold materials constant to isolate symbol publication from file exclusions.
	opts.Admission.ParseTags = nil
	opts.Admission.ExcludedTags = nil
	g, r, err := buildFacts(ctx, opts, snapshot, a.Facts)
	if err != nil {
		return nil, err
	}
	full := crossFileUses(want)
	nodes := g.Nodes()
	admitted := crossFileRelations(nodes, g.Relations())
	if err := checkAdmission(a, want, admitted, nodes); err != nil {
		return nil, err
	}
	pairs, err := observeDependencies(ctx, g)
	if err != nil {
		return nil, err
	}
	if err := checkDependencyPairs("analysis admission", a.Dependencies, pairs); err != nil {
		return nil, err
	}
	selected := crossFileUses(admitted)
	p := &projectionReport{
		Assessments: map[analysis.Level]assessment{
			analysis.O0: structureScore,
			analysis.O1: assess(analysis.O1, evaluate(o, crossGraph)),
		},
		Levels:                map[analysis.Level]levelWork{analysis.O0: work(structureReport), a.Report.Analysis.Level: work(a.Report), report.Analysis.Level: work(report)},
		MatchedDocumentPairs:  documentPairs,
		MatchedDirectoryPairs: len(edges) - documentPairs,
		MatchedRelations:      len(want),
		FullNodes:             len(a.Nodes),
		Nodes:                 r.Nodes,
		Total:                 len(full),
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
		{Path: "ui/view.ts", Content: []byte(`import {load} from "../model"
export function render(){ const row=load(); const text=row.label; return text }`)},
	}
	a, err := observe(ctx, "", "sites", docs)
	if err != nil {
		t.Fatal(err)
	}
	p, err := measureProjection(ctx, corpusOptions(""), "sites", a, &oracle.Snapshot{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Levels[analysis.O2].Nodes != p.FullNodes || p.Levels[analysis.O1].Nodes == 0 || p.MatchedDocumentPairs != 1 || p.MatchedDirectoryPairs != 1 || p.MatchedRelations != 2 || p.Total != 2 || p.Retained != p.Total || p.Nodes >= p.FullNodes {
		t.Fatalf("projection: %+v", p)
	}
}

// +case=Equal totals cannot hide a changed owner, evidence or directed pair.
func TestProjectionRejectsSubstitution(t *testing.T) {
	full := observed{
		Nodes:     []cg.Node{{ID: "v", Kind: cg.Variable}},
		Relations: []cg.Relation{{Source: "handle", Target: "v", Kind: cg.Encloses}},
	}
	nodes := []cg.Node{{ID: "handle", Kind: cg.Function}, {ID: "other", Kind: cg.Function}}
	original := cg.Relation{ID: "call", Source: "v", Target: "load", Kind: cg.Calls, Confidence: cg.Exact, Evidence: []cg.Evidence{{Basis: "binding", Confidence: cg.Exact}}}
	want := map[string]cg.Relation{original.ID: original}
	moved := original
	moved.ID, moved.Source = "projected", "handle"
	check := func(edge cg.Relation) error {
		return checkAdmission(full, want, map[string]cg.Relation{edge.ID: edge}, nodes)
	}
	if err := check(moved); err != nil {
		t.Fatal(err)
	}
	wrong := moved
	wrong.Source = "other"
	if check(wrong) == nil {
		t.Fatal("accepted another function as caller")
	}
	wrong = moved
	wrong.Evidence = nil
	if check(wrong) == nil {
		t.Fatal("accepted missing evidence")
	}
	full.Relations = append(full.Relations, cg.Relation{Source: "other", Target: "v", Kind: cg.Captures})
	if check(moved) == nil {
		t.Fatal("accepted reassignment of a captured binding")
	}
	for _, level := range []string{"document", "directory"} {
		pairs := []dependencyEdge{{Source: level + ":a", Target: level + ":b"}}
		reversed := []dependencyEdge{{Source: level + ":b", Target: level + ":a"}}
		if checkDependencyPairs(level, pairs, reversed) == nil {
			t.Errorf("accepted reversed %s dependency", level)
		}
	}
}
