package evaluation_test

import (
	"fmt"
	"path"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

type dependencyEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

type targetScore struct {
	hit, supported bool
	other          int
}

type dependency struct{ document, target string }

// +spec=Any direct use establishes the document-to-declaration dependency.
// A navigation edge or an import alone never supplies this proof.
// +link=component://docs/verifier/corpus.md#依赖覆盖
func directUses(relations []cg.Relation, nodeKeys map[string]string) map[dependency]bool {
	uses := map[dependency]bool{}
	for _, r := range relations {
		if target := nodeKeys[r.Target]; target != "" && (r.Kind.IsUse() || r.Kind == oracle.References) {
			uses[dependency{r.Location.Path, target}] = true
		}
	}
	return uses
}

// The oracle grades the occurrence and target. Evidence checks only the
// completeness of the explanation, not the truth of each premise.
func supportedEvidence(r cg.Relation) bool {
	var strongest cg.Confidence
	for _, proof := range r.Evidence {
		if at := proof.Location; at != nil && (at.Path == "" || at.StartByte < 0 || at.EndByte <= at.StartByte) {
			return false
		}
		if proof.Basis == "" || !proof.Confidence.Valid() {
			return false
		}
		strongest = strongest.Stronger(proof.Confidence)
	}
	return strongest.Valid() && strongest == r.Confidence
}

// +spec=One correct use establishes a document's dependency on a declaration. Calls and references share this denominator.
// +link=component://docs/verifier/typescript.md
func measureBoundaries(e *evaluation, o *oracle.Snapshot, refs, calls map[string]targetScore, uses map[dependency]bool, edges []dependencyEdge) {
	pairs := map[dependency]bool{}
	for _, group := range []struct {
		kind   cg.RelationKind
		truth  map[string]oracle.Occurrence
		scores map[string]targetScore
	}{{oracle.References, o.References, refs}, {cg.Calls, o.Calls, calls}} {
		for key, use := range group.truth {
			if use.Class != "internal" {
				continue
			}
			target := o.Declarations[use.Target].Span.Path
			if target == "" {
				continue
			}
			score := group.scores[key]
			tier := o.Boundary(use.Site.Path, target)
			m := e.metric("boundary/" + tier + "/" + string(group.kind))
			m.Expected++
			if score.hit {
				m.Found++
			}
			m.Unexpected += score.other
			pair := dependency{use.Site.Path, use.Target}
			pairs[pair] = uses[pair]
			if group.kind == cg.Calls {
				proof := e.metric("boundary/" + tier + "/call_evidence")
				if !score.hit {
					continue
				}
				proof.Expected++
				if score.supported {
					proof.Found++
				} else {
					e.Findings = append(e.Findings, finding{Category: "incomplete_call_evidence", Site: use.Site, Expected: use.Target})
				}
			}
		}
	}
	documents := map[dependencyEdge]bool{}
	directories := map[dependencyEdge]bool{}
	for p, hit := range pairs {
		d := o.Declarations[p.target]
		tier := o.Boundary(p.document, d.Span.Path)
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
			e.Findings = append(e.Findings, finding{Category: "missing_dependency/" + tier + "/" + string(d.Kind), Site: oracle.Site{Path: p.document}, Expected: p.target})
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
// +link=component://docs/verifier/corpus.md#依赖覆盖
func measureLevel(e *evaluation, level string, expected, actual map[dependencyEdge]bool, id func(string) string) {
	m := e.metric("boundary/" + level + "_pairs")
	m.Expected = len(expected)
	for pair := range expected {
		if actual[dependencyEdge{id(pair.Source), id(pair.Target)}] {
			m.Found++
			continue
		}
		e.Findings = append(e.Findings, finding{Category: "missing_" + level + "_pair", Site: oracle.Site{Path: pair.Source}, Expected: pair.Target})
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
	o := oracle.Snapshot{Workspaces: map[string]string{"app/a.ts": "app", "app/b.ts": "app", "lib/a.ts": "lib"},
		Declarations: map[string]oracle.Declaration{"a": {Span: oracle.Site{Path: "lib/a.ts"}}, "b": {Span: oracle.Site{Path: "app/b.ts"}}},
		References:   map[string]oracle.Occurrence{}, Calls: map[string]oracle.Occurrence{}}
	for i, target := range []string{"a", "a", "b"} {
		s := oracle.Site{Path: "app/a.ts", Start: i, End: i + 1}
		o.References[s.Key()] = oracle.Occurrence{Site: s, Target: target, Class: "internal"}
	}
	o.Calls["call"] = o.References["app/a.ts:0:1"]
	o.Calls["dispatch"] = oracle.Occurrence{Class: "runtime_dispatch"}
	e := evaluation{Measurements: map[string]*measurement{}}
	measureBoundaries(&e, &o, map[string]targetScore{"app/a.ts:1:2": {hit: true, other: 1}}, nil, map[dependency]bool{{"app/a.ts", "a"}: true}, nil)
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
	o := oracle.Snapshot{Declarations: map[string]oracle.Declaration{
		"a": {Span: oracle.Site{Path: "lib/api.ts"}}, "b": {Span: oracle.Site{Path: "lib/api.ts"}},
		"local": {Span: oracle.Site{Path: "app.ts"}}, "peer": {Span: oracle.Site{Path: "other.ts"}},
	}, References: map[string]oracle.Occurrence{}, Calls: map[string]oracle.Occurrence{}}
	for i, target := range []string{"a", "b", "a", "local", "peer"} {
		at := oracle.Site{Path: "app.ts", Start: i, End: i + 1}
		o.References[at.Key()] = oracle.Occurrence{Site: at, Target: target, Class: "internal"}
	}
	o.Calls["call"] = o.References["app.ts:0:1"]
	score := func(edges []dependencyEdge) *evaluation {
		e := &evaluation{Measurements: map[string]*measurement{}}
		measureBoundaries(e, &o, nil, nil, nil, edges)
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

// +case=An unclassified use can prove a dependency without proving a call.
// A classified call must still explain the confidence of the matched target.
func TestDependencyClassificationAndEvidence(t *testing.T) {
	at := cg.Location{Path: "app.ts", StartByte: 1, EndByte: 6}
	s := location(at)
	o := oracle.Snapshot{Declarations: map[string]oracle.Declaration{"decl": {Span: oracle.Site{Path: "lib.ts"}}},
		Calls: map[string]oracle.Occurrence{s.Key(): {Class: "internal", Target: "decl", Site: s}}}
	keys := map[string]string{"target": "decl"}
	for _, tc := range []struct {
		kind                 cg.RelationKind
		proof                cg.Confidence
		use, call, supported int
	}{
		{cg.BindsTo, cg.Exact, 0, 0, 0},
		{cg.Uses, cg.Exact, 1, 0, 0},
		{cg.Calls, cg.Constrained, 1, 1, 0},
		{cg.Calls, cg.Exact, 1, 1, 1},
	} {
		r := cg.Relation{Kind: tc.kind, Location: at, Target: "target", Confidence: cg.Exact, Evidence: []cg.Evidence{{Basis: "test", Confidence: tc.proof}}}
		e := evaluation{Measurements: map[string]*measurement{}, Bindings: map[cg.RelationKind]*bindings{}, Unassessed: map[string]int{}}
		a := observed{Relations: []cg.Relation{r}}
		calls := compareBindings(&e, cg.Calls, &o, keys, a)
		measureBoundaries(&e, &o, nil, calls, directUses(a.Relations, keys), nil)
		check := func(name string, hit, total int) {
			t.Helper()
			if got := e.metric("boundary/cross_document/" + name); got.Found != hit || got.Expected != total {
				t.Fatalf("%v %s: %+v", tc, name, got)
			}
		}
		check("dependencies", tc.use, 1)
		check("calls", tc.call, 1)
		check("call_evidence", tc.supported, tc.call)
	}
}
