package evaluation_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

// bindingObservation adapts the graph vocabulary to the independent oracle's
// identifier-binding metric. It does not assess operation kinds; semantic kind
// contracts are tested by source fixtures in the root and semantics suites.
// Raw observed artifacts always retain their original kinds.
func bindingObservation(a observed) observed {
	out := a
	out.Relations = nil
	seen := map[string]bool{}
	add := func(r cg.Relation) {
		key := fmt.Sprintf("%s/%s/%s/%s/%d/%d", r.Source, r.Target, r.Kind, r.Location.Path, r.Location.StartByte, r.Location.EndByte)
		if r.Kind == cg.References {
			if seen[key] {
				return
			}
			seen[key] = true
		}
		out.Relations = append(out.Relations, r)
	}
	names := calleeLocations(a.Facts)
	for _, r := range a.Relations {
		switch r.Kind {
		case cg.Uses, cg.Reads, cg.Writes, cg.UsesType:
			r.Kind = cg.References
			add(r)
		case cg.Calls:
			add(r)
			// A separate use binds the token to the class, variable,
			// parameter or field that supplies the invoked function.
			if len(r.Evidence) > 0 && !slices.ContainsFunc(r.Evidence, func(e cg.Evidence) bool {
				return e.Basis != "callable_binding" && e.Basis != "callable_argument" && e.Basis != "constructor_implementation"
			}) {
				continue
			}
			if at, ok := names[r.Location]; ok {
				r.Kind = cg.References
				r.Location = at
				add(r)
			}
		case cg.Captures: // Additional lexical-lifetime evidence, not another identifier occurrence.
		default:
			add(r)
		}
	}
	out.Report.Diagnostics = append([]cg.Diagnostic(nil), a.Report.Diagnostics...)
	for i := range out.Report.Diagnostics {
		d := &out.Report.Diagnostics[i]
		if d.Code == "unresolved_reference" || d.Code == "dynamic_reference" {
			d.Relation = cg.References
		}
	}
	return out
}

// +spec=Only the callee token denotes the invocation target. Receiver text
// can be absent on a reference, and arguments may repeat the same name.
// +link=component://docs/verifier/corpus.md#依赖覆盖
func calleeLocations(files []cg.Facts) map[cg.Location]cg.Location {
	names := make(map[cg.Location]cg.Location)
	for _, f := range files {
		for _, c := range f.Calls {
			if c.NameLocation != nil {
				names[c.Location] = *c.NameLocation
				continue
			}
			// Retained observations may predate NameLocation. Only a unique
			// lexical match can be used for those calls.
			for _, ref := range f.References {
				at := ref.Location
				if at.StartByte < c.Location.StartByte || at.EndByte > c.Location.EndByte || c.Name != ref.Name || c.Receiver != ref.Receiver {
					continue
				}
				if _, exists := names[c.Location]; exists {
					delete(names, c.Location)
					break
				}
				names[c.Location] = at
			}
		}
	}
	return names
}

// +case=The binding metric must not invent a second lexical target for an indirect call.
// +link=component://docs/verifier/corpus.md
func TestCallableObservation(t *testing.T) {
	token := cg.Location{Path: "app.ts", StartByte: 10, EndByte: 14}
	expr := cg.Location{Path: "app.ts", StartByte: 10, EndByte: 16}
	f := cg.Facts{Path: expr.Path, References: []cg.FactReference{{Name: "load", Location: token}}, Calls: []cg.FactCall{{Name: "load", Location: expr}}}
	call := cg.Relation{Kind: cg.Calls, Location: expr, Target: "function", Evidence: []cg.Evidence{{Basis: "callable_binding"}}}
	read := cg.Relation{Kind: cg.Reads, Location: token, Target: "alias"}
	out := bindingObservation(observed{Facts: []cg.Facts{f}, Relations: []cg.Relation{call, read}})
	if len(out.Relations) != 2 || out.Relations[0].Kind != cg.Calls || out.Relations[0].Target != "function" || out.Relations[1].Kind != cg.References || out.Relations[1].Target != "alias" {
		t.Fatal(out.Relations)
	}
	call.Evidence = []cg.Evidence{{Basis: "imported_binding"}}
	out = bindingObservation(observed{Facts: []cg.Facts{f}, Relations: []cg.Relation{call}})
	if len(out.Relations) != 2 || out.Relations[1].Kind != cg.References || out.Relations[1].Target != "function" || out.Relations[1].Location != token {
		t.Fatal(out.Relations)
	}
}

// +case=A callback argument contributes a call target without changing
// the selector's own binding. Independent direct evidence still counts.
// +link=component://docs/verifier/corpus.md#依赖覆盖
func TestCallbackFieldObservation(t *testing.T) {
	token := cg.Location{Path: "run.go", StartByte: 12, EndByte: 16}
	expr := cg.Location{Path: "run.go", StartByte: 10, EndByte: 18}
	f := cg.Facts{Path: expr.Path, Calls: []cg.FactCall{{Location: expr, NameLocation: &token}}}
	call := cg.Relation{Kind: cg.Calls, Location: expr, Target: "function", Evidence: []cg.Evidence{{Basis: "callable_argument"}}}
	read := cg.Relation{Kind: cg.Reads, Location: token, Target: "field"}
	raw := observed{Facts: []cg.Facts{f}, Relations: []cg.Relation{call, read}}
	got := bindingObservation(raw).Relations
	if len(got) != 2 || got[0].Kind != cg.Calls || got[0].Target != "function" || got[1].Kind != cg.References || got[1].Target != "field" || got[1].Location != token || raw.Relations[1].Kind != cg.Reads {
		t.Fatal(got)
	}
	raw.Relations[0].Evidence = append(raw.Relations[0].Evidence, cg.Evidence{Basis: "imported_binding"})
	got = bindingObservation(raw).Relations
	if len(got) != 3 || got[1].Kind != cg.References || got[1].Target != "function" || got[1].Location != token || got[2].Target != "field" {
		t.Fatal(got)
	}
}

// +case=The selector in obj.reader.load(load) and its argument have distinct bindings.
func TestSelectorObservation(t *testing.T) {
	call := cg.Location{Path: "a.go", StartByte: 10, EndByte: 31}
	name := cg.Location{Path: "a.go", StartByte: 21, EndByte: 25}
	arg := cg.Location{Path: "a.go", StartByte: 26, EndByte: 30}
	f := cg.Facts{Path: call.Path, Calls: []cg.FactCall{{Name: "load", Receiver: "obj.reader", Location: call, NameLocation: &name}},
		References: []cg.FactReference{{Name: "load", Location: name}, {Name: "load", Location: arg}}}
	a := bindingObservation(observed{Facts: []cg.Facts{f}, Relations: []cg.Relation{{Kind: cg.Calls, Location: call, Target: "method"}, {Kind: cg.Uses, Location: arg, Target: "variable"}}})
	if len(a.Relations) != 3 || a.Relations[1].Kind != cg.References || a.Relations[1].Location != name || a.Relations[1].Target != "method" || a.Relations[2].Kind != cg.References || a.Relations[2].Target != "variable" {
		t.Fatal(a.Relations)
	}
}

// +case=An interface call has a statically named member even when the
// implementation is selected at runtime. Compare both source ranges.
// +link=component://docs/verifier/corpus.md#依赖覆盖
func TestChainedCalleeToken(t *testing.T) {
	const src = `package p
type Reader interface{Load()}
type Job struct{reader Reader}
func run(job Job){job.reader.Load()}`
	a, err := observe(t.Context(), "", "callee", []cg.Document{{Path: "app.go", Content: []byte(src)}})
	if err != nil {
		t.Fatal(err)
	}
	start := strings.LastIndex(src, "Load")
	want := oracle.Site{Path: "app.go", Start: start, End: start + len("Load")}
	if len(a.Facts) != 1 || len(a.Facts[0].Calls) != 1 {
		t.Fatalf("unexpected facts: %v", a.Facts)
	}
	call := a.Facts[0].Calls[0]
	if call.NameLocation == nil || location(*call.NameLocation) != want || call.Location.StartByte >= start {
		t.Fatalf("missing token in %+v", call)
	}
	for _, r := range bindingObservation(a).Relations {
		if r.Kind == cg.References && location(r.Location) == want {
			for _, n := range a.Nodes {
				if n.ID == r.Target && n.QualifiedName == "Reader.Load" {
					return
				}
			}
		}
	}
	t.Fatal("selector did not retain its interface declaration")
}
