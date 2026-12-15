package corpus_test

import (
	"fmt"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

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
func measureBoundaries(e *evaluation, o *oracle, refs, calls map[string]targetScore) {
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
	for p, hit := range pairs {
		d := o.Declarations[p.target]
		tier := o.boundary(p.document, d.Span.Path)
		m := e.metric("boundary/" + tier + "/dependencies")
		m.Expected++
		if hit {
			m.Found++
		} else if tier != "same_document" {
			e.Findings = append(e.Findings, finding{Category: "missing_dependency/" + tier + "/" + string(d.Kind), Site: site{Path: p.document}, Expected: p.target})
		}
	}
}

func renderBoundaries(b *strings.Builder, e *evaluation) {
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
	measureBoundaries(&e, &o, map[string]targetScore{"app/a.ts:1:2": {hit: true, other: 1}}, nil)
	for key, want := range map[string]measurement{
		"cross_workspace/dependencies": {Expected: 1, Found: 1}, "cross_workspace/references": {Expected: 2, Found: 1, Unexpected: 1},
		"cross_workspace/calls": {Expected: 1}, "within_workspace/dependencies": {Expected: 1},
	} {
		if got := e.metric("boundary/" + key); *got != want {
			t.Errorf("%s: got %+v, want %+v", key, got, want)
		}
	}
	if len(e.Findings) != 1 || e.Findings[0].Expected != "b" {
		t.Fatal(e.Findings)
	}
}
