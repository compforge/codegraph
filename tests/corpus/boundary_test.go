package corpus_test

import (
	"fmt"
	"path"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

type dependencyEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

type targetScore struct {
	hit   bool
	other int
}

func (o *oracle) boundary(from, to string) string {
	if from == to {
		return "same_document"
	}
	a, b := o.Workspaces[from], o.Workspaces[to]
	if a == "" || b == "" {
		return "cross_document"
	}
	if a != b {
		return "cross_workspace"
	}
	return "within_workspace"
}

// +spec=One correct use establishes a document's dependency on a declaration. Calls and references share this denominator.
// +link=component://docs/corpus/typescript.md
func measureBoundaries(e *evaluation, o *oracle, refs, calls map[string]targetScore, edges []dependencyEdge) {
	type dependency struct{ document, target string }
	pairs := map[dependency]bool{}
	for _, group := range []struct {
		kind   cg.RelationKind
		truth  map[string]occurrence
		scores map[string]targetScore
	}{{cg.References, o.References, refs}, {cg.Calls, o.Calls, calls}} {
		for key, use := range group.truth {
			if use.Class != "internal" {
				continue
			}
			target := o.Declarations[use.Target].Span.Path
			if target == "" {
				continue
			}
			score := group.scores[key]
			tier := o.boundary(use.Site.Path, target)
			m := e.metric("boundary/" + tier + "/" + string(group.kind))
			m.Expected++
			if score.hit {
				m.Found++
			}
			m.Unexpected += score.other
			pair := dependency{use.Site.Path, use.Target}
			pairs[pair] = pairs[pair] || score.hit
		}
	}
	documents := map[dependencyEdge]bool{}
	directories := map[dependencyEdge]bool{}
	for p, hit := range pairs {
		d := o.Declarations[p.target]
		tier := o.boundary(p.document, d.Span.Path)
		if tier != "same_document" {
			documents[dependencyEdge{p.document, d.Span.Path}] = true
			from, to := path.Dir(p.document), path.Dir(d.Span.Path)
			if from != to {
				directories[dependencyEdge{from, to}] = true
			}
		}
		m := e.metric("boundary/" + tier + "/dependencies")
		m.Expected++
		if hit {
			m.Found++
		} else if tier != "same_document" {
			e.Findings = append(e.Findings, finding{Category: "missing_dependency/" + tier + "/" + string(d.Kind), Site: site{Path: p.document}, Expected: p.target})
		}
	}
	if edges == nil {
		return
	}
	actual := map[dependencyEdge]bool{}
	for _, edge := range edges {
		actual[edge] = true
	}
	measureLevel(e, "document", documents, actual, cg.DocumentID)
	measureLevel(e, "directory", directories, actual, cg.DirectoryID)
}

// +spec=Any published direct dependency can support an expected ordered pair. Other graph edges have no negative oracle.
// +link=component://docs/corpus.md#依赖覆盖
func measureLevel(e *evaluation, level string, expected, actual map[dependencyEdge]bool, id func(string) string) {
	m := e.metric("boundary/" + level + "_pairs")
	m.Expected = len(expected)
	for pair := range expected {
		if actual[dependencyEdge{id(pair.Source), id(pair.Target)}] {
			m.Found++
			continue
		}
		e.Findings = append(e.Findings, finding{Category: "missing_" + level + "_pair", Site: site{Path: pair.Source}, Expected: pair.Target})
	}
}

func renderBoundaries(b *strings.Builder, e *evaluation) {
	if e.Measurements["boundary/document_pairs"] != nil {
		b.WriteString("| Graph | Direct document pairs | Direct directory pairs |\n|---|---:|---:|\n")
		for _, prefix := range []string{"", "source_only/"} {
			docs := e.Measurements[prefix+"boundary/document_pairs"]
			dirs := e.Measurements[prefix+"boundary/directory_pairs"]
			if docs == nil || dirs == nil {
				continue
			}
			label := "evaluated"
			if prefix != "" {
				label = "source only"
			}
			fmt.Fprintf(b, "| %s | %d / %d | %d / %d |\n", label, docs.Found, docs.Expected, dirs.Found, dirs.Expected)
		}
		b.WriteString("\n")
	} else {
		b.WriteString("Direct document and directory pairs were not recorded.\n\n")
	}

	header := false
	for _, prefix := range []string{"", "source_only/"} {
		for _, tier := range []string{"cross_workspace", "within_workspace", "cross_document", "same_document"} {
			row := prefix + "boundary/" + tier + "/"
			if e.Measurements[row+"dependencies"] == nil && e.Measurements[row+"imports"] == nil {
				continue
			}
			if !header {
				b.WriteString("| Graph | Boundary | Document → Symbol | Imports | References | Calls | Other targets (imports / refs / calls) |\n|---|---|---:|---:|---:|---:|---:|\n")
				header = true
			}
			label := "evaluated"
			if prefix != "" {
				label = "source only"
			}
			fmt.Fprintf(b, "| %s | %s |", label, tier)
			var other []string
			for _, kind := range []string{"dependencies", "imports", "references", "calls"} {
				m := e.Measurements[row+kind]
				if m == nil {
					b.WriteString(" — |")
					if kind != "dependencies" {
						other = append(other, "—")
					}
					continue
				}
				fmt.Fprintf(b, " %d / %d |", m.Found, m.Expected)
				if kind != "dependencies" {
					other = append(other, fmt.Sprint(m.Unexpected))
				}
			}
			fmt.Fprintf(b, " %s |\n", strings.Join(other, " / "))
		}
	}
	if header {
		b.WriteString("\n")
	}
}

func TestBoundaryCoverage(t *testing.T) {
	o := oracle{Workspaces: map[string]string{"app/a.ts": "app", "app/b.ts": "app", "lib/a.ts": "lib"},
		Declarations: map[string]declaration{"a": {Span: site{Path: "lib/a.ts"}}, "b": {Span: site{Path: "app/b.ts"}}},
		References:   map[string]occurrence{}, Calls: map[string]occurrence{}}
	for i, target := range []string{"a", "a", "b"} {
		s := site{"app/a.ts", i, i + 1}
		o.References[s.key()] = occurrence{Site: s, Target: target, Class: "internal"}
	}
	o.Calls["call"] = o.References["app/a.ts:0:1"]
	o.Calls["dispatch"] = occurrence{Class: "runtime_dispatch"}
	e := evaluation{Measurements: map[string]*measurement{}}
	measureBoundaries(&e, &o, map[string]targetScore{"app/a.ts:1:2": {hit: true, other: 1}}, nil, nil)
	for key, want := range map[string]measurement{
		"cross_workspace/dependencies": {Expected: 1, Found: 1}, "cross_workspace/references": {Expected: 2, Found: 1, Unexpected: 1},
		"cross_workspace/calls": {Expected: 1}, "within_workspace/dependencies": {Expected: 1},
	} {
		if got := e.metric("boundary/" + key); *got != want {
			t.Errorf("%s: got %+v, want %+v", key, got, want)
		}
	}
	if e.Measurements["boundary/document_pairs"] != nil || e.Measurements["boundary/directory_pairs"] != nil {
		t.Fatal("missing graph evidence was scored")
	}
	if len(e.Findings) != 1 || e.Findings[0].Expected != "b" {
		t.Fatal(e.Findings)
	}
}

// +case=Published file and directory pairs are measured independently of symbol hits, repeated uses and other dependency evidence.
func TestDirectDependencyCoverage(t *testing.T) {
	docs := []cg.Document{
		{Path: "app.ts", Content: []byte(`import {a,b} from "./lib/api"; export function main(){a(); b(); a()}`)},
		{Path: "lib/api.ts", Content: []byte(`export function a(){} export function b(){}`)},
	}
	graph, err := observe(t.Context(), "", "levels", docs)
	if err != nil {
		t.Fatal(err)
	}
	o := oracle{Declarations: map[string]declaration{
		"a": {Span: site{Path: "lib/api.ts"}}, "b": {Span: site{Path: "lib/api.ts"}},
		"local": {Span: site{Path: "app.ts"}}, "peer": {Span: site{Path: "other.ts"}},
	}, References: map[string]occurrence{}, Calls: map[string]occurrence{}}
	for i, target := range []string{"a", "b", "a", "local", "peer"} {
		at := site{"app.ts", i, i + 1}
		o.References[at.key()] = occurrence{Site: at, Target: target, Class: "internal"}
	}
	o.Calls["call"] = o.References["app.ts:0:1"]
	score := func(edges []dependencyEdge) *evaluation {
		e := &evaluation{Measurements: map[string]*measurement{}}
		measureBoundaries(e, &o, nil, nil, edges)
		return e
	}
	// Even with no matched symbol sites, the query can prove the coarser edges.
	got := score(graph.Dependencies)
	if *got.metric("boundary/document_pairs") != (measurement{Expected: 2, Found: 1}) || *got.metric("boundary/directory_pairs") != (measurement{Expected: 1, Found: 1}) {
		t.Fatalf("unexpected coverage: %+v, edges: %v", got.Findings, graph.Dependencies)
	}
	reverse := score([]dependencyEdge{
		{cg.DocumentID("lib/api.ts"), cg.DocumentID("app.ts")},
		{cg.DirectoryID("lib"), cg.DirectoryID(".")},
	})
	base := runReport{Status: "measured", Evaluation: got}
	current := runReport{Status: "measured", Evaluation: reverse}
	losses, err := compareBaseline(base, current)
	if err != nil || len(losses) != 2 {
		t.Fatalf("expected both regressions: %v %v", losses, err)
	}
	empty := score([]dependencyEdge{})
	if m := empty.Measurements["boundary/document_pairs"]; m == nil || m.Expected != 2 || m.Found != 0 {
		t.Fatal("empty publication must count as missing")
	}
}
