package cases

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

func checkCase(t *testing.T, spec Case, docs []cg.Document, g *cg.Graph, report analysis.GraphReport) {
	for _, want := range spec.Symbols {
		n := symbol(t, g, want.Name)
		if n.Kind != want.Kind {
			t.Errorf("%s: got %s, want %s", want.Name, n.Kind, want.Kind)
		}
	}
	if spec.Diagnostics != nil || spec.Missed != nil || spec.Analysis != nil {
		check := func(channel string, records []cg.Diagnostic, want []string) {
			t.Helper()
			var codes []string
			for _, d := range records {
				codes = append(codes, d.Code)
			}
			slices.Sort(codes)
			slices.Sort(want)
			if !slices.Equal(codes, want) {
				t.Errorf("%s: got %q, want %q", channel, codes, want)
			}
		}
		check("diagnostics", report.Diagnostics, spec.Diagnostics)
		check("missed", report.Remarks.Missed, spec.Missed)
		check("analysis", report.Remarks.Analysis, spec.Analysis)
	}
	checkRelations(t, g, contents(docs), spec.Relations)
	checkDependencies(t, g, "Document", cg.DocumentID, spec.Documents)
	checkDependencies(t, g, "Directory", cg.DirectoryID, spec.Directories)
}

func contents(docs []cg.Document) map[string]string {
	content := make(map[string]string, len(docs))
	for _, doc := range docs {
		content[doc.Path] = string(doc.Content)
	}
	return content
}

func symbol(t *testing.T, g *cg.Graph, name string) cg.Node {
	t.Helper()
	file, qualified, _ := strings.Cut(name, "#")
	if file == "" || qualified == "" {
		t.Fatalf("expected path#qualifiedName, got %q", name)
	}
	file, line, located := strings.Cut(file, ":")
	nodes := g.Find(file, "", qualified)
	if located {
		number, err := strconv.Atoi(line)
		if err != nil || number < 1 {
			t.Fatalf("%s: expected a positive declaration line", name)
		}
		nodes = slices.DeleteFunc(nodes, func(n cg.Node) bool {
			return n.NameLocation == nil || n.NameLocation.Line != number
		})
	}
	if len(nodes) != 1 {
		t.Fatalf("%s: expected one declaration, got %d", name, len(nodes))
	}
	return nodes[0]
}

// +spec=For each selected source and operation, compare the complete set of
// expressions and targets. Extra candidates must fail even on a correct hit.
// +link=component://docs/verifier/cases.md#断言范围
func checkRelations(t *testing.T, g *cg.Graph, content map[string]string, relations []relationSpec) {
	type group struct {
		source string
		kind   cg.RelationKind
	}
	groups := map[group]map[string]relationSpec{}
	for _, r := range relations {
		if (!r.Kind.IsUse() && r.Kind != cg.Aliases) || r.Targets == nil || r.Expression == "" {
			t.Fatalf("expected a use or alias relation, expression and explicit targets: %+v", r)
		}
		key := group{r.Source, r.Kind}
		if groups[key] == nil {
			groups[key] = map[string]relationSpec{}
		}
		if _, exists := groups[key][r.Expression]; exists {
			t.Fatalf("%s %s: duplicate expression %q", r.Source, r.Kind, r.Expression)
		}
		groups[key][r.Expression] = r
	}
	for key, expected := range groups {
		source := symbol(t, g, key.source)
		actual := map[string][]cg.Relation{}
		for _, edge := range g.RelationsFrom(source.ID, key.kind) {
			if edge.Kind != key.kind {
				continue
			}
			at := edge.Location
			if at.Path != source.Location.Path || at.StartByte < source.Location.StartByte || at.EndByte > source.Location.EndByte {
				t.Fatalf("%s: %s outside declaration at %+v", key.source, key.kind, at)
			}
			text := content[at.Path][at.StartByte:at.EndByte]
			actual[text] = append(actual[text], edge)
		}
		for text, want := range expected {
			if !strings.Contains(content[source.Location.Path][source.Location.StartByte:source.Location.EndByte], text) {
				t.Fatalf("%s: expression %q absent from source", key.source, text)
			}
			checkTargets(t, g, want, actual[text])
			delete(actual, text)
		}
		for text := range actual {
			t.Errorf("%s: unexpected %s at %q", key.source, key.kind, text)
		}
	}
}

func checkTargets(t *testing.T, g *cg.Graph, want relationSpec, edges []cg.Relation) {
	remaining := map[string]string{}
	for _, target := range want.Targets {
		n := symbol(t, g, target)
		if _, exists := remaining[n.ID]; exists {
			t.Fatalf("%s %q: duplicate target %q", want.Source, want.Expression, target)
		}
		remaining[n.ID] = target
	}
	for _, edge := range edges {
		name, ok := remaining[edge.Target]
		if !ok {
			n, _ := g.Node(edge.Target)
			t.Errorf("%s %s %q: unexpected target %s at %v, want %q", want.Source, want.Kind, want.Expression, n.QualifiedName, n.Location, want.Targets)
			continue
		}
		delete(remaining, edge.Target)
		if want.Confidence != "" && edge.Confidence != want.Confidence {
			t.Errorf("%s %q -> %s: got confidence %s, want %s", want.Source, want.Expression, name, edge.Confidence, want.Confidence)
		}
		if want.Basis != "" && (len(edge.Evidence) != 1 || edge.Evidence[0].Basis != want.Basis) {
			t.Errorf("%s %q -> %s: got evidence %v, want %s", want.Source, want.Expression, name, edge.Evidence, want.Basis)
		}
	}
	for _, name := range remaining {
		t.Errorf("%s %s %q: missing target %s", want.Source, want.Kind, want.Expression, name)
	}
}

// +case=Check each original use ID at its exact aggregate endpoints. A
// different proof on the same file pair cannot satisfy this assertion.
// +link=component://docs/backend/graph.md
func checkDependencies(t *testing.T, g *cg.Graph, level string, id func(string) string, expected []dependency) {
	rows, err := g.Query(t.Context(), "MATCH (:"+level+")-[d:depends_on]->(:"+level+") RETURN d", nil)
	if err != nil {
		t.Fatal(err)
	}
	type pair struct{ from, to string }
	pairs := map[pair]bool{}
	proofs := map[string]pair{}
	for _, row := range rows {
		edge := row["d"].(cg.Relation)
		p := pair{edge.Source, edge.Target}
		pairs[p] = true
		for _, proof := range edge.SourceRelationIDs {
			if _, exists := proofs[proof]; exists {
				t.Errorf("%s: duplicate proof %s", level, proof)
			}
			proofs[proof] = p
		}
	}
	for _, want := range expected {
		p := pair{id(want.Source), id(want.Target)}
		for _, endpoint := range []string{p.from, p.to} {
			if _, ok := g.Node(endpoint); !ok {
				t.Fatalf("unknown %s endpoint %s", level, endpoint)
			}
		}
		if pairs[p] == want.Absent {
			t.Errorf("%s %s -> %s: expected presence=%t", level, want.Source, want.Target, !want.Absent)
		}
	}
	for _, edge := range g.Relations() {
		if !edge.Kind.IsUse() {
			continue
		}
		from, _ := g.Node(edge.Source)
		to, _ := g.Node(edge.Target)
		if from.Location == nil || to.Location == nil {
			continue
		}
		a, b := from.Location.Path, to.Location.Path
		if level == "Directory" {
			a, b = path.Dir(a), path.Dir(b)
		}
		got, found := proofs[edge.ID]
		if a == b && found || a != b && got != (pair{id(a), id(b)}) {
			t.Errorf("%s: %s %s -> %s has incorrect %s projection %v", edge.Location.Path, edge.Kind, a, b, level, got)
		}
	}
}
