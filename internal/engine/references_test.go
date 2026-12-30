package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
)

func sourceReferences(g *graph.Graph, kind pkg.RelationKind, name string) []pkg.Node {
	var out []pkg.Node
	for _, n := range g.Nodes() {
		if n.Kind.IsOccurrence() && n.ReferenceKind == pkg.ReferenceKind(kind) && (name == "" || n.Name == name) {
			out = append(out, n)
		}
	}
	return out
}

// These expectations come from source syntax, not the extractor's Facts view.
func TestSourceUsesSurviveMissingTargets(t *testing.T) {
	for _, tc := range []struct{ path, source string }{
		{"app.go", "package p\nfunc entry(){ remote.Work(); remote.Work() }"},
		{"app.py", "def entry():\n    remote.Work()\n    remote.Work()\n"},
		{"app.js", "function entry(){ remote.Work(); remote.Work(); }"},
		{"app.ts", "function entry(){ remote.Work(); remote.Work(); }"},
		{"app.tsx", "function entry(){ remote.Work(); remote.Work(); }"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			g, report, err := Analyze(context.Background(), "partial", []Document{{Path: tc.path, Content: []byte(tc.source)}}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(report.Documents, []string{tc.path}) {
				t.Fatal(report)
			}
			for _, kind := range []pkg.RelationKind{pkg.Calls} {
				uses := sourceReferences(g, kind, "Work")
				if len(uses) != 2 || uses[0].ID == uses[1].ID {
					t.Fatalf("%s: %+v", kind, uses)
				}
				for _, n := range uses {
					at := n.Location
					if at == nil || at.Path != tc.path || !strings.Contains(tc.source[at.StartByte:at.EndByte], "Work") || n.Receiver != "remote" {
						t.Fatal(n)
					}
					owner := g.RelationsFrom(n.ID, pkg.OccursIn)
					if len(owner) != 1 {
						t.Fatal(owner)
					}
					parent, ok := g.Node(owner[0].Target)
					if !ok || parent.Kind != pkg.Function || parent.Name != "entry" {
						t.Fatal(parent)
					}
					if len(g.RelationsFrom(n.ID, pkg.BindsTo)) != 0 {
						t.Fatal("invented an external target", n)
					}
					if len(g.RelationsTo(n.ID, pkg.Declares, pkg.Encloses, pkg.Contains)) != 0 {
						t.Fatal("use became a declaration", n)
					}
					rows := query(t, g, "MATCH (n {id:$id}) RETURN n, n.receiver AS receiver, n.referenceKind AS referenceKind", map[string]any{"id": n.ID})
					if len(rows) != 1 || rows[0]["receiver"] != "remote" || rows[0]["referenceKind"] != string(kind) || !reflect.DeepEqual(rows[0]["n"], n) {
						t.Fatal(rows)
					}
					// Returned source-use values are as detached as declaration nodes.
					n.Location.StartByte = -1
					original, _ := g.Node(n.ID)
					if original.Location.StartByte < 0 {
						t.Fatal("aliased location")
					}
				}
			}
			rows := query(t, g, "MATCH (use:CallSite {referenceKind:'calls'})-[:occurs_in]->(owner) OPTIONAL MATCH (use)-[binding:binds_to]->(target) RETURN use, owner, binding, target", nil)
			if len(rows) != 2 {
				t.Fatal("unbound sites disappeared from query", rows)
			}
			for _, row := range rows {
				if row["target"] != nil || row["binding"] != nil {
					t.Fatal(row)
				}
			}
			for _, n := range g.Find(tc.path, "", "") {
				if n.Kind.IsOccurrence() {
					t.Fatal("Find includes a non-declaration", n)
				}
			}
			for _, r := range g.Relations() {
				if r.Kind == pkg.Calls || r.Kind == pkg.Reads {
					t.Fatal("unloaded target was fabricated", r)
				}
				if _, ok := g.Node(r.Source); !ok {
					t.Fatal(r)
				}
				if _, ok := g.Node(r.Target); !ok {
					t.Fatal(r)
				}
			}
			if len(report.Gaps()) == 0 {
				t.Fatal("missing binding limitations")
			}
		})
	}
}

func TestSourceUseOwnershipAndBindingEvidence(t *testing.T) {
	g, _, err := Analyze(context.Background(), "uses", []Document{
		{Path: "a.go", Content: []byte("package p\ntype Box struct{}\nfunc (Box) Run(){}\nfunc target(){}\nfunc entry(b Box){ target(); b.Run() }")},
		{Path: "a.py", Content: []byte("def target():\n    pass\ndef outer():\n    def inner():\n        target()\n    return inner\ntarget()\n")},
		{Path: "a.ts", Content: []byte("class Box { run() {} }; function entry(x: any) { x.run(); }")},
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var nested, topLevel bool
	for _, n := range sourceReferences(g, pkg.Calls, "target") {
		if n.Location.Path != "a.py" {
			continue
		}
		owner := g.RelationsFrom(n.ID, pkg.OccursIn)
		if len(owner) != 1 {
			t.Fatal(owner)
		}
		parent, _ := g.Node(owner[0].Target)
		nested = nested || parent.Name == "inner"
		topLevel = topLevel || parent.Kind == pkg.DocumentNodeKind
	}
	if !nested || !topLevel {
		t.Fatal("lost nested or top-level use ownership", g.Nodes())
	}
	seen := map[pkg.Confidence]bool{}
	for _, r := range g.Relations() {
		if r.Kind != pkg.Calls && r.Kind != pkg.Reads {
			continue
		}
		source, _ := g.Node(r.Source)
		if source.Kind.IsOccurrence() {
			continue
		}
		kind := r.Kind
		matched := 0
		for _, n := range sourceReferences(g, kind, "") {
			if *n.Location != r.Location {
				continue
			}
			owner := g.RelationsFrom(n.ID, pkg.OccursIn)
			if len(owner) != 1 || owner[0].Target != r.Source {
				continue
			}
			for _, binding := range g.RelationsFrom(n.ID, pkg.BindsTo) {
				if binding.Target != r.Target {
					continue
				}
				if binding.Confidence != r.Confidence || !reflect.DeepEqual(binding.Evidence, r.Evidence) || binding.Location != r.Location {
					t.Fatal("projection changed evidence", r, binding)
				}
				matched++
				seen[r.Confidence] = true
			}
		}
		if matched != 1 {
			t.Fatalf("binding has %d source uses: %+v", matched, r)
		}
	}
	if !seen[pkg.Exact] || !seen[pkg.Constrained] || !seen[pkg.Speculative] {
		t.Fatal("fixture did not exercise evidence tiers", seen)
	}
}

// +case=Adding documents updates previous target sets and confidence without changing source-use identity or previous publications.
func TestSourceUsesRebindOnAddedDocuments(t *testing.T) {
	ctx := context.Background()
	b, err := NewBatch("snapshot", Options{})
	if err != nil {
		t.Fatal(err)
	}
	add := func(path, source string) *graph.Graph {
		t.Helper()
		if err := b.AddDocuments(ctx, Document{Path: path, Content: []byte(source)}); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		return b.Result()
	}
	first := add("entry.go", "package p\nfunc entry(){ Work() }")
	uses := sourceReferences(first, pkg.Calls, "Work")
	if len(uses) != 1 || len(first.RelationsFrom(uses[0].ID, pkg.BindsTo)) != 0 {
		t.Fatal(first.Nodes())
	}
	id := uses[0].ID
	second := add("work.go", "package p\nfunc Work(){}")
	secondNodes, secondEdges := second.Nodes(), second.Relations()
	bound := second.RelationsFrom(id, pkg.BindsTo)
	if len(bound) != 1 || bound[0].Confidence != pkg.Exact {
		t.Fatal(bound)
	}
	if n, ok := second.Node(id); !ok || !reflect.DeepEqual(n, uses[0]) {
		t.Fatal("source identity changed", n)
	}
	// Static analysis accepts incomplete or conflicting code. A second possible
	// declaration revises an existing exact binding rather than just appending.
	third := add("other.go", "package p\nfunc Work(){}")
	rebound := third.RelationsFrom(id, pkg.BindsTo)
	if len(rebound) != 2 {
		t.Fatal(rebound)
	}
	retainedID := false
	for _, r := range rebound {
		if r.Confidence != pkg.Constrained {
			t.Fatal("stale exact proof", r)
		}
		if r.ID == bound[0].ID {
			retainedID = true
		}
	}
	if !retainedID {
		t.Fatal("changed evidence renamed relation")
	}
	owner := third.RelationsFrom(id, pkg.OccursIn)[0].Target
	calls := third.RelationsFrom(owner, pkg.Calls)
	if len(calls) != 2 || calls[0].Confidence != pkg.Constrained || calls[1].Confidence != pkg.Constrained {
		t.Fatal(calls)
	}
	if len(first.RelationsFrom(id, pkg.BindsTo)) != 0 || !reflect.DeepEqual(second.Nodes(), secondNodes) || !reflect.DeepEqual(second.Relations(), secondEdges) {
		t.Fatal("supplementation mutated old publications")
	}
	// Material order and duplicate submission cannot alter published facts.
	reverse, _, err := Analyze(ctx, "snapshot", []Document{
		{Path: "other.go", Content: []byte("package p\nfunc Work(){}")},
		{Path: "work.go", Content: []byte("package p\nfunc Work(){}")},
		{Path: "entry.go", Content: []byte("package p\nfunc entry(){ Work() }")},
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(third.Nodes(), reverse.Nodes()) || !reflect.DeepEqual(third.Relations(), reverse.Relations()) {
		t.Fatal("order-dependent graph")
	}
	again := add("entry.go", "package p\nfunc entry(){ Work() }")
	if !reflect.DeepEqual(again.Nodes(), third.Nodes()) || !reflect.DeepEqual(again.Relations(), third.Relations()) {
		t.Fatal("duplicate submission changed graph")
	}
}

func TestSourceUseBudgetsPreservePublication(t *testing.T) {
	ctx := context.Background()
	docs := []Document{
		{Path: "base.go", Content: []byte("package p\nfunc target(){}")},
		{Path: "entry.go", Content: []byte("package p\nfunc entry(){ target(); missing() }")},
	}
	complete, report, err := Analyze(ctx, "snapshot", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	evidence := 0
	for _, r := range complete.Relations() {
		evidence += len(r.Evidence)
	}
	// Exactly filling every budget succeeds; only the next addition fails.
	if _, _, err := Analyze(ctx, "snapshot", docs, Options{Resources: ResourcePolicy{MaxNodes: report.Nodes, MaxRelations: report.Relations, MaxEvidence: evidence}}); err != nil {
		t.Fatal("exact budget rejected", err)
	}
	for name, opts := range map[string]Options{
		"nodes":     {Resources: ResourcePolicy{MaxNodes: report.Nodes - 1}},
		"relations": {Resources: ResourcePolicy{MaxRelations: report.Relations - 1}},
		"evidence":  {Resources: ResourcePolicy{MaxEvidence: evidence - 1}},
	} {
		t.Run(name, func(t *testing.T) {
			b, err := NewBatch("snapshot", opts)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.addDocumentsSync(ctx, docs[0]); err != nil {
				t.Fatal(err)
			}
			previous := b.Result()
			_, err = b.addDocumentsSync(ctx, docs[1])
			if !errors.Is(err, ErrBuildBudget) {
				t.Fatal("source uses escaped budget", err)
			}
			limit, option := opts.Resources.MaxNodes, "MaxNodes"
			switch name {
			case "relations":
				limit, option = opts.Resources.MaxRelations, "MaxRelations"
			case "evidence":
				limit, option = opts.Resources.MaxEvidence, "MaxEvidence"
			}
			var budget *BuildBudgetError
			wrapped := fmt.Errorf("build graph: %w", err)
			if !errors.Is(wrapped, ErrBuildBudget) || !errors.As(wrapped, &budget) {
				t.Fatalf("lost budget contract through wrapping: %v", wrapped)
			}
			if budget.Stage != "source-use" || budget.Resource != option || budget.Used != limit || budget.Adding != 1 || budget.Limit != limit {
				t.Fatalf("wrong budget details: %+v", budget)
			}
			want := fmt.Sprintf("build budget exceeded: source-use %s (used=%d, adding=1, limit=%d)", option, limit, limit)
			if err.Error() != want {
				t.Fatalf("budget error = %q, want %q", err, want)
			}
			if b.Result() != previous {
				t.Fatal("failed build replaced publication")
			}
		})
	}
}

func TestSourceUseCapabilities(t *testing.T) {
	for _, c := range Capabilities() {
		if c.Language == "gomod" || c.Language == "json" || c.Language == "toml" {
			if len(c.References) != 0 || len(c.SourceItems) != 0 {
				t.Fatal("manifest advertised source-use support", c)
			}
			continue
		}
		if !slices.Contains(c.Relations, pkg.Uses) || slices.Contains(c.References, pkg.ReferenceKind(pkg.Uses)) {
			t.Fatal("uses belongs to relations only", c)
		}
		if !slices.Contains(c.References, pkg.CallReference) || !slices.Contains(c.References, pkg.ReferenceKind(pkg.Reads)) || !slices.Contains(c.Relations, pkg.OccursIn) || !slices.Contains(c.Relations, pkg.BindsTo) {
			t.Fatal(c)
		}
		if !slices.Contains(c.SourceItems, pkg.Import) {
			t.Fatal(c)
		}
		if (c.Language == "javascript" || c.Language == "typescript" || c.Language == "tsx") != slices.Contains(c.SourceItems, pkg.Export) {
			t.Fatal(c)
		}
		for _, kind := range c.Declarations {
			if !kind.IsDeclaration() {
				t.Fatal(c)
			}
		}
	}
	if caps := Capabilities("rust", "java"); len(caps) != 0 {
		t.Fatal(caps)
	}
}
