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
		if r.Kind == oracle.References {
			if seen[key] {
				return
			}
			seen[key] = true
		}
		out.Relations = append(out.Relations, r)
	}
	names := calleeLocations(a.Facts)
	properties := directProperties(a)
	for _, r := range a.Relations {
		switch r.Kind {
		case cg.Uses, cg.Reads, cg.Writes, cg.UsesType:
			r.Kind = oracle.References
			add(r)
		case cg.Calls:
			add(r)
			// A separate use binds the token to the class, variable,
			// parameter or field that supplies the invoked function.
			if len(r.Evidence) > 0 && !slices.ContainsFunc(r.Evidence, func(e cg.Evidence) bool {
				switch e.Basis {
				case "callable_binding":
					return r.Target != "" && properties[r.Location] == r.Target
				case "callable_argument", "callable_result", "constructor_implementation":
					return false
				default:
					return true
				}
			}) {
				continue
			}
			if at, ok := names[r.Location]; ok {
				r.Kind = oracle.References
				r.Location = at
				add(r)
			}
		case cg.Captures: // Additional lexical-lifetime evidence, not another identifier occurrence.
		default:
			add(r)
		}
	}
	normalize := func(records []cg.Diagnostic) []cg.Diagnostic {
		records = slices.Clone(records)
		for i := range records {
			d := &records[i]
			if d.Code == "unresolved_reference" || d.Code == "dynamic_reference" {
				d.Relation = oracle.References
			}
		}
		return records
	}
	out.Report.Diagnostics = normalize(a.Report.Diagnostics)
	out.Report.Remarks.Missed = normalize(a.Report.Remarks.Missed)
	out.Report.Remarks.Analysis = normalize(a.Report.Remarks.Analysis)
	return out
}

// +spec=A callable property can be both the selector binding and the
// invoked body. Require a read of its owner at the receiver span so an
// alias or a different object's same-named property cannot earn a hit.
// +link=component://docs/verifier/typescript.md#评分与边界
func directProperties(a observed) map[cg.Location]string {
	names := map[string]string{}
	for _, n := range a.Nodes {
		if n.Kind == cg.Property {
			names[n.ID] = n.Name
		}
	}
	if len(names) == 0 {
		return nil
	}

	type member struct{ owner, name string }
	properties := map[member]string{}
	reads := map[oracle.Site]string{}
	for _, r := range a.Relations {
		switch r.Kind {
		case cg.Contains:
			if name, ok := names[r.Target]; ok {
				recordUniqueTarget(properties, member{r.Source, name}, r.Target)
			}
		case cg.Reads:
			recordUniqueTarget(reads, location(r.Location), r.Target)
		}
	}
	direct := map[cg.Location]string{}
	for _, f := range a.Facts {
		for _, call := range f.Calls {
			if call.Receiver == "" || call.NameLocation == nil {
				continue
			}
			// An annotated object can read an interface member while
			// invoking the concrete property that implements it.
			if _, bound := reads[location(*call.NameLocation)]; bound {
				continue
			}
			receiver := location(call.Location)
			receiver.End = receiver.Start + len(call.Receiver)
			if id := properties[member{reads[receiver], call.Name}]; id != "" {
				direct[call.Location] = id
			}
		}
	}
	return direct
}

// Keep ambiguous sites empty even if a later edge repeats one candidate.
func recordUniqueTarget[K comparable](index map[K]string, key K, target string) {
	if prev, ok := index[key]; ok && prev != target {
		target = ""
	}
	index[key] = target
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
	call := cg.Relation{Kind: cg.Calls, Location: expr, Target: "function"}
	read := cg.Relation{Kind: cg.Reads, Location: token, Target: "alias"}
	for _, basis := range []string{"callable_binding", "callable_argument", "callable_result"} {
		call.Evidence = []cg.Evidence{{Basis: basis}}
		out := bindingObservation(observed{Facts: []cg.Facts{f}, Relations: []cg.Relation{call, read}})
		if len(out.Relations) != 2 || out.Relations[0].Kind != cg.Calls || out.Relations[0].Target != "function" || out.Relations[1].Kind != oracle.References || out.Relations[1].Target != "alias" {
			t.Errorf("%s: %v", basis, out.Relations)
		}
		// Removing the lexical read must leave a missing reference.
		out = bindingObservation(observed{Facts: []cg.Facts{f}, Relations: []cg.Relation{call}})
		if len(out.Relations) != 1 || out.Relations[0].Kind != cg.Calls {
			t.Errorf("%s: %v", basis, out.Relations)
		}
	}
	call.Evidence = []cg.Evidence{{Basis: "callable_result"}, {Basis: "imported_binding"}}
	out := bindingObservation(observed{Facts: []cg.Facts{f}, Relations: []cg.Relation{call}})
	if len(out.Relations) != 2 || out.Relations[1].Kind != oracle.References || out.Relations[1].Target != "function" || out.Relations[1].Location != token {
		t.Fatal(out.Relations)
	}
}

// +case=Calling a copied function value does not bind the selector to its original key.
// +link=component://docs/verifier/typescript.md#评分与边界
func TestCallablePropertyObservation(t *testing.T) {
	expr := cg.Location{Path: "a.ts", StartByte: 0, EndByte: 8} // obj.fn()
	name := cg.Location{Path: expr.Path, StartByte: 4, EndByte: 6}
	receiver := cg.Location{Path: expr.Path, EndByte: 3}
	call := cg.FactCall{Name: "fn", Receiver: "obj", Location: expr, NameLocation: &name}
	a := observed{
		Facts: []cg.Facts{{Path: expr.Path, Calls: []cg.FactCall{call}}},
		Nodes: []cg.Node{{ID: "key", Kind: cg.Property, Name: "fn"}},
		Relations: []cg.Relation{
			{Kind: cg.Calls, Location: expr, Target: "key", Evidence: []cg.Evidence{{Basis: "callable_binding"}}},
			{Kind: cg.Contains, Source: "owner", Target: "key"},
			{Kind: cg.Reads, Location: receiver, Target: "owner"},
		},
	}
	check := func(want bool) {
		t.Helper()
		got := bindingObservation(a)
		found := slices.ContainsFunc(got.Relations, func(r cg.Relation) bool {
			return r.Kind == oracle.References && r.Location == name && r.Target == "key"
		})
		if found != want {
			t.Fatalf("selector binding = %t, want %t: %v", found, want, got.Relations)
		}
	}
	check(true)
	a.Relations = append(a.Relations, cg.Relation{Kind: cg.Reads, Location: name, Target: "interfaceMember"})
	check(false)
	a.Relations = a.Relations[:len(a.Relations)-1]
	a.Nodes[0].Name = "other"
	check(false)
	a.Nodes[0].Name = "fn"
	a.Relations[2].Target = "copy"
	check(false)
	a.Relations = append(a.Relations, cg.Relation{Kind: cg.Reads, Location: receiver, Target: "owner"})
	check(false)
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
	if len(got) != 2 || got[0].Kind != cg.Calls || got[0].Target != "function" || got[1].Kind != oracle.References || got[1].Target != "field" || got[1].Location != token || raw.Relations[1].Kind != cg.Reads {
		t.Fatal(got)
	}
	raw.Relations[0].Evidence = append(raw.Relations[0].Evidence, cg.Evidence{Basis: "imported_binding"})
	got = bindingObservation(raw).Relations
	if len(got) != 3 || got[1].Kind != oracle.References || got[1].Target != "function" || got[1].Location != token || got[2].Target != "field" {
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
	if len(a.Relations) != 3 || a.Relations[1].Kind != oracle.References || a.Relations[1].Location != name || a.Relations[1].Target != "method" || a.Relations[2].Kind != oracle.References || a.Relations[2].Target != "variable" {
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
		if r.Kind == oracle.References && location(r.Location) == want {
			for _, n := range a.Nodes {
				if n.ID == r.Target && n.QualifiedName == "Reader.Load" {
					return
				}
			}
		}
	}
	t.Fatal("selector did not retain its interface declaration")
}
