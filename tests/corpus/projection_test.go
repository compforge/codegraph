package corpus_test

import (
	"context"
	"testing"

	cg "github.com/compforge/codegraph"
)

type projectionReport struct {
	FullNodes int `json:"fullNodes"`
	Nodes     int `json:"nodes"`
	Total     int `json:"total"`
	Retained  int `json:"retained"`
}

// Initializer ownership can move to an enclosing callable. Match the actual
// use site and declaration target, preserving kind and confidence.
type dependencySite struct {
	Site       site
	Target     string
	Kind       cg.RelationKind
	Confidence cg.Confidence
}

func crossFileUses(nodes []cg.Node, relations []cg.Relation) map[dependencySite]bool {
	paths := map[string]string{}
	for _, n := range nodes {
		if n.Location != nil {
			paths[n.ID] = n.Location.Path
		}
	}
	uses := map[dependencySite]bool{}
	for _, r := range relations {
		switch r.Kind {
		case cg.Calls, cg.Reads, cg.Writes, cg.UsesType:
			if path := paths[r.Target]; path != "" && path != r.Location.Path {
				uses[dependencySite{location(r.Location), r.Target, r.Kind, r.Confidence}] = true
			}
		}
	}
	return uses
}

func measureProjection(ctx context.Context, module, snapshot string, a observed) (*projectionReport, error) {
	opts := corpusOptions(module)
	opts.Admission = cg.AnalysisAdmission()
	// Hold materials constant to isolate symbol publication from file exclusions.
	opts.Admission.ParseTags = nil
	opts.Admission.ExcludedTags = nil
	b, err := cg.NewBuilder(snapshot, opts)
	if err != nil {
		return nil, err
	}
	if err = b.Add(a.Facts...); err != nil {
		return nil, err
	}
	g, r, err := b.Build(ctx)
	if err != nil {
		return nil, err
	}
	full := crossFileUses(a.Nodes, a.Relations)
	selected := crossFileUses(g.Nodes(), g.Relations())
	p := &projectionReport{FullNodes: len(a.Nodes), Nodes: r.Nodes, Total: len(full)}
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
	p, err := measureProjection(ctx, "", "sites", a)
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 2 || p.Retained != p.Total || p.Nodes >= p.FullNodes {
		t.Fatalf("projection: %+v", p)
	}
}
