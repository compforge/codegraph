package evaluation_test

import (
	"fmt"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

// Signature punctuation may differ between parsers. These named members
// have stable identities for both endpoints even outside the span contract.
func symbolTarget(d oracle.Declaration) bool {
	return d.Supported || d.ParameterProperty ||
		d.Kind == cg.Property && d.Reason == "property" ||
		d.Kind == cg.Method && d.Reason == "method_signature"
}

// +spec=A named TypeScript function signature owns its type uses even
// without a body. This does not make it an implementation target.
// +link=component://docs/verifier/typescript.md#评分与边界
func symbolOwner(d oracle.Declaration) bool {
	return symbolTarget(d) || d.Kind == cg.Function && d.Reason == "overload_or_ambient"
}

// +spec=One ordered declaration pair earns one hit, regardless of how often
// the source uses the target. A sibling declaration cannot earn that hit.
// +link=component://docs/verifier/corpus.md#依赖覆盖
func measureSymbolPairs(e *evaluation, o *oracle.Snapshot, relations []cg.Relation, keys map[string]string) {
	owners := map[string][]string{}
	for id, d := range o.Declarations {
		if symbolOwner(d) {
			owners[d.Span.Path] = append(owners[d.Span.Path], id)
		}
	}
	expected := map[dependencyEdge]bool{}
	for _, sites := range []map[string]oracle.Occurrence{o.References, o.Calls} {
		for _, use := range sites {
			target, ok := expectedSymbol(o, use)
			if !ok || target.Span.Path == use.Site.Path {
				continue
			}
			// Select the innermost eligible declaration in the independent inventory.
			// Top-level statements and ties have no unique symbol owner.
			owner, width := "", -1
			for _, id := range owners[use.Site.Path] {
				span := o.Declarations[id].Span
				if span.Start > use.Site.Start || span.End < use.Site.End {
					continue
				}
				size := span.End - span.Start
				if width < 0 || size < width {
					owner, width = id, size
				} else if size == width {
					owner = ""
				}
			}
			if owner == "" {
				e.Unassessed["symbol_pairs/no_unique_owner"]++
				continue
			}
			expected[dependencyEdge{owner, use.Target}] = true
		}
	}
	actual := map[dependencyEdge]cg.Confidence{}
	for _, r := range relations {
		if !r.Kind.IsUse() && r.Kind != oracle.References {
			continue
		}
		pair := dependencyEdge{keys[r.Source], keys[r.Target]}
		if expected[pair] {
			actual[pair] = actual[pair].Stronger(r.Confidence)
		}
	}
	for pair := range expected {
		best := actual[pair]
		for _, threshold := range []cg.Confidence{cg.Exact, cg.Constrained, cg.Speculative} {
			m := e.metric("symbol_pairs/cross_document/" + string(threshold))
			m.Expected++
			if best.AtLeast(threshold) {
				m.Found++
			}
		}
		if !best.Valid() {
			e.Findings = append(e.Findings, finding{Category: "missing_symbol_pair", Site: o.Declarations[pair.Source].NameSite, Expected: pair.Target})
		}
	}
}

// +spec=At independently resolved sites count distinct emitted cross-file
// targets, including a remote candidate when the oracle selected a local.
// +link=component://docs/verifier/corpus.md#依赖覆盖
func measureSymbolTargets(e *evaluation, o *oracle.Snapshot, kind cg.RelationKind, truth map[string]oracle.Occurrence, candidates map[oracle.Site]map[string]bool, keys, paths map[string]string) {
	metric := "symbol_targets/cross_document/" + string(kind)
	m := e.metric(metric)
	for _, use := range truth {
		if target, ok := expectedSymbol(o, use); ok && target.Span.Path != use.Site.Path {
			m.Expected++
		}
	}
	for at, targets := range candidates {
		use := truth[at.Key()]
		_, eligible := expectedSymbol(o, use)
		seen := map[string]bool{}
		for id := range targets {
			path := paths[id]
			if path == at.Path {
				continue
			}
			if path == "" || !eligible {
				e.Unassessed[metric]++
				continue
			}
			if key := keys[id]; key != "" {
				if seen[key] {
					continue
				}
				seen[key] = true
			}
			if keys[id] == use.Target {
				m.Found++
			} else {
				m.Unexpected++
			}
		}
	}
}

func expectedSymbol(o *oracle.Snapshot, use oracle.Occurrence) (oracle.Declaration, bool) {
	target := o.Declarations[use.Target]
	return target, (use.Class == "internal" || use.Class == "outside_contract") && symbolTarget(target)
}

func renderSymbolPairs(b *strings.Builder, e *evaluation) {
	if e.Measurements["symbol_pairs/cross_document/exact"] == nil {
		return
	}
	b.WriteString("| Cross-document symbol pairs | Found / expected |\n|---|---:|\n")
	for _, c := range []cg.Confidence{cg.Exact, cg.Constrained, cg.Speculative} {
		m := e.Measurements["symbol_pairs/cross_document/"+string(c)]
		fmt.Fprintf(b, "| At least %s | %d / %d |\n", c, m.Found, m.Expected)
	}
	fmt.Fprintf(b, "\nCross-document sites without a unique source declaration: %d.\n\n", e.Unassessed["symbol_pairs/no_unique_owner"])
	b.WriteString("| Cross-document targets | Oracle-match precision | Site recall | Other targets | Unassessed |\n|---|---:|---:|---:|---:|\n")
	for _, kind := range []cg.RelationKind{oracle.References, cg.Calls} {
		key := "symbol_targets/cross_document/" + string(kind)
		if m := e.Measurements[key]; m != nil {
			fmt.Fprintf(b, "| %s | %s | %s | %d | %d |\n", kind, percentage(m.Found, m.Found+m.Unexpected), percentage(m.Found, m.Expected), m.Unexpected, e.Unassessed[key])
		}
	}
	b.WriteString("\n")
}

// +case=Two callers in the same file share a callee. Repeated calls and
// stronger evidence for the first caller cannot hide the second missing edge.
func TestCrossDocumentSymbolPairs(t *testing.T) {
	o := &oracle.Snapshot{Declarations: map[string]oracle.Declaration{
		"a": {Span: oracle.Site{Path: "a.ts", Start: 0, End: 20}, Supported: true},
		"b": {Span: oracle.Site{Path: "a.ts", Start: 21, End: 40}, Supported: true},
		"f": {Span: oracle.Site{Path: "f.ts", Start: 1, End: 10}, Supported: true},
	}, Calls: map[string]oracle.Occurrence{}}
	for _, i := range []int{5, 10, 26, 50} {
		s := oracle.Site{Path: "a.ts", Start: i, End: i + 2}
		o.Calls[s.Key()] = oracle.Occurrence{Site: s, Class: "internal", Target: "f"}
	}
	e := evaluation{Measurements: map[string]*measurement{}, Unassessed: map[string]int{}}
	measureSymbolPairs(&e, o, []cg.Relation{
		{Source: "A", Target: "F", Kind: cg.Calls, Confidence: cg.Constrained},
		{Source: "A", Target: "F", Kind: cg.Reads, Confidence: cg.Speculative},
		{Source: "B", Target: "F", Kind: cg.Contains, Confidence: cg.Exact},
	}, map[string]string{"A": "a", "B": "b", "F": "f"})
	if m := e.metric("symbol_pairs/cross_document/constrained"); m.Expected != 2 || m.Found != 1 || e.metric("symbol_pairs/cross_document/exact").Found != 0 || len(e.Findings) != 1 || e.Unassessed["symbol_pairs/no_unique_owner"] != 1 {
		t.Fatal(e)
	}
}

// +case=A property signature owns its type. An ordinary object initializer
// uses the enclosing declaration even when its key has the same name.
func TestSymbolPairMemberOwner(t *testing.T) {
	o := &oracle.Snapshot{Declarations: map[string]oracle.Declaration{
		"outer":  {Span: oracle.Site{Path: "a.ts", Start: 0, End: 40}, Supported: true},
		"field":  {Span: oracle.Site{Path: "a.ts", Start: 2, End: 10}, Kind: cg.Property, Reason: "property"},
		"key":    {Span: oracle.Site{Path: "a.ts", Start: 20, End: 30}, Kind: cg.Property, Reason: "object_property"},
		"target": {Span: oracle.Site{Path: "b.ts", Start: 0, End: 5}, Supported: true},
		"member": {Span: oracle.Site{Path: "b.ts", Start: 10, End: 15}, Kind: cg.Property, Reason: "property"},
	}, References: map[string]oracle.Occurrence{
		"type":  {Site: oracle.Site{Path: "a.ts", Start: 5, End: 8}, Class: "internal", Target: "target"},
		"value": {Site: oracle.Site{Path: "a.ts", Start: 25, End: 28}, Class: "outside_contract", Target: "member"},
	}}
	e := evaluation{Measurements: map[string]*measurement{}, Unassessed: map[string]int{}}
	measureSymbolPairs(&e, o, []cg.Relation{
		{Source: "F", Target: "T", Kind: cg.UsesType, Confidence: cg.Exact},
		{Source: "O", Target: "M", Kind: cg.Uses, Confidence: cg.Exact},
	}, map[string]string{"O": "outer", "F": "field", "T": "target", "M": "member"})
	if m := e.metric("symbol_pairs/cross_document/exact"); m.Found != 2 || m.Expected != 2 {
		t.Fatal(e)
	}
}

// +case=An extra target at a correct site and a remote target at a local
// site both lower precision. A silent miss only lowers recall.
func TestCrossDocumentTargets(t *testing.T) {
	o := &oracle.Snapshot{Declarations: map[string]oracle.Declaration{
		"field": {Span: oracle.Site{Path: "b.ts", Start: 0, End: 3}, Kind: cg.Property, Reason: "property"},
		"local": {Span: oracle.Site{Path: "a.ts", Start: 0, End: 3}, Supported: true},
	}}
	hit, miss, local, unknown := oracle.Site{Path: "a.ts", Start: 1, End: 2}, oracle.Site{Path: "a.ts", Start: 3, End: 4}, oracle.Site{Path: "a.ts", Start: 5, End: 6}, oracle.Site{Path: "a.ts", Start: 7, End: 8}
	truth := map[string]oracle.Occurrence{
		hit.Key():     {Class: "outside_contract", Target: "field", Site: hit},
		miss.Key():    {Class: "outside_contract", Target: "field", Site: miss},
		local.Key():   {Class: "internal", Target: "local", Site: local},
		unknown.Key(): {Class: "unknown", Site: unknown},
	}
	candidates := map[oracle.Site]map[string]bool{hit: {"B": true, "B2": true, "C": true, "A": true}, local: {"B": true}, unknown: {"B": true}}
	e := evaluation{Measurements: map[string]*measurement{}, Unassessed: map[string]int{}}
	measureSymbolTargets(&e, o, oracle.References, truth, candidates, map[string]string{"B": "field", "B2": "field", "A": "local"}, map[string]string{"A": "a.ts", "B": "b.ts", "B2": "b.ts", "C": "c.ts"})
	key := "symbol_targets/cross_document/references"
	if m := e.metric(key); *m != (measurement{Expected: 2, Found: 1, Unexpected: 2}) || e.Unassessed[key] != 1 {
		t.Fatal(e)
	}
}

// +case=The enclosing function and the implementation cannot earn
// credit for a missing overload, even if both use the same type.
// +link=component://tests/cases/testdata/typescript/types/signature-owners/case.toml
func TestSignatureOwnerMissingEdge(t *testing.T) {
	name := oracle.Site{Path: "a.ts", Start: 12, End: 16}
	o := &oracle.Snapshot{Declarations: map[string]oracle.Declaration{
		"outer":     {Span: oracle.Site{Path: "a.ts", End: 100}, Supported: true},
		"signature": {NameSite: name, Span: oracle.Site{Path: "a.ts", Start: 10, End: 30}, Kind: cg.Function, Reason: "overload_or_ambient"},
		"body":      {Span: oracle.Site{Path: "a.ts", Start: 32, End: 60}, Supported: true},
		"type":      {Span: oracle.Site{Path: "b.ts", End: 12}, Supported: true},
	}, References: map[string]oracle.Occurrence{
		"return": {Site: oracle.Site{Path: "a.ts", Start: 22, End: 26}, Target: "type", Class: "internal"},
	}}
	e := evaluation{Measurements: map[string]*measurement{}, Unassessed: map[string]int{}}
	measureSymbolPairs(&e, o, []cg.Relation{
		{Source: "outer", Target: "type", Kind: cg.UsesType, Confidence: cg.Exact},
		{Source: "body", Target: "type", Kind: cg.UsesType, Confidence: cg.Exact},
	}, map[string]string{"outer": "outer", "body": "body", "type": "type"})
	if m := e.metric("symbol_pairs/cross_document/constrained"); m.Expected != 1 || m.Found != 0 || len(e.Findings) != 1 || e.Findings[0].Site != name {
		t.Fatalf("pairs=%+v findings=%+v", m, e.Findings)
	}
}
