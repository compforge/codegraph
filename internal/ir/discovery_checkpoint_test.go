package ir

import (
	"bytes"
	"encoding/gob"
	"maps"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Reject incomplete discovery tables before any pass can index the
// wrong syntax table or silently drop a dependency.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointDiscoveryInputs(t *testing.T) {
	const path = "types.ts"
	target := DeclarationRef(path, 0)
	premature := mergedGraph(t).Uses[path]
	for name, damage := range map[string]func(*graphRecord, *fileInputRecord){
		"valid":               nil,
		"document":            func(_ *graphRecord, d *fileInputRecord) { d.Path = "other.ts" },
		"missing call":        func(_ *graphRecord, d *fileInputRecord) { d.Calls = d.Calls[1:] },
		"duplicate":           func(_ *graphRecord, d *fileInputRecord) { d.Calls[1].Ordinal = 0 },
		"ordinal":             func(_ *graphRecord, d *fileInputRecord) { d.Calls[1].Ordinal = 2 },
		"callee":              func(_ *graphRecord, d *fileInputRecord) { d.Calls[1].NameSpan = d.Calls[0].NameSpan },
		"call qualifier":      func(_ *graphRecord, d *fileInputRecord) { d.Calls[0].StandaloneQualifier = &target },
		"callee out of range": func(_ *graphRecord, d *fileInputRecord) { d.Calls[0].CalleeReference = 2 },
		"callee wrong role":   func(_ *graphRecord, d *fileInputRecord) { d.Calls[0].CalleeReference = 1 },
		"call owner":          func(_ *graphRecord, d *fileInputRecord) { d.Calls[0].Owner = -2 },
		"call origin":         func(_ *graphRecord, d *fileInputRecord) { d.Calls[0].Origin = "bogus" },
		"admission":           func(_ *graphRecord, d *fileInputRecord) { d.Calls[0].Excluded = true },
		"invalid declaration": func(_ *graphRecord, d *fileInputRecord) { d.Declarations[0].NameSpan.End = 100 },
		"invalid literal":     func(_ *graphRecord, d *fileInputRecord) { d.Values = &ValueFlow{FunctionLiterals: map[Span]int{{}: 3}} },
		"member document": func(_ *graphRecord, d *fileInputRecord) {
			d.Selections = map[Span]selectionRecord{{}: {Kind: Union, Parts: []selectionRecord{{Kind: Union, Members: []MethodTarget{{BindingTarget: BindingTarget{Ref: DocumentRef(path), Confidence: Exact}}}}}}}
		},
		"call import": func(_ *graphRecord, d *fileInputRecord) {
			d.Calls[0].Imported, d.Calls[0].StandaloneImport = true, &target
		},
		"invalid deferred qualifier": func(_ *graphRecord, d *fileInputRecord) { d.DeferredQualifiers = map[int]Ref{0: target} },
		"reference import":           func(_ *graphRecord, d *fileInputRecord) { d.References[0].Direct = &target },
		"missing reference":          func(_ *graphRecord, d *fileInputRecord) { d.References = nil },
		"reference owner":            func(_ *graphRecord, d *fileInputRecord) { d.References[0].Owner = 3 },
		"decorated":                  func(_ *graphRecord, d *fileInputRecord) { d.References[0].Decorated = 3 },
		"origin":                     func(_ *graphRecord, d *fileInputRecord) { d.References[0].Fallback = 255 },
		"reference kind":             func(v *graphRecord, _ *fileInputRecord) { v.Files[0].References[0].Kind = pkg.UsesResource },
		"resource owner": func(v *graphRecord, _ *fileInputRecord) {
			v.Files[0].ResourceReferences = []ResourceReference{{Owner: 3}}
		},
		"dependency": func(v *graphRecord, _ *fileInputRecord) { v.Edges[0].RelationKind = pkg.Decorates },
		"binding state": func(v *graphRecord, _ *fileInputRecord) {
			v.Bindings = []ReferenceBinding{{Path: path, State: Bound}}
		},
		"conflicting origin": func(v *graphRecord, d *fileInputRecord) {
			v.Bindings = []ReferenceBinding{{Path: path, State: Unresolved, Origin: pkg.OriginExternal}}
			var site ReferenceInput
			site.SetFallback(pkg.OriginBuiltin)
			d.References[0].Fallback = site.fallback
		},
		"premature diagnostic": func(v *graphRecord, _ *fileInputRecord) {
			v.RecordedFindings = []Finding{{Code: "unresolved_call", Path: path}}
		},
		"premature use": func(v *graphRecord, _ *fileInputRecord) { v.Files[0].Uses = premature },
	} {
		t.Run(name, func(t *testing.T) {
			g := mergedGraph(t)
			g.Uses = nil
			v, err := g.View(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			graph := graphRecord{
				Files: []fileRecord{v.fileRecord(path)},
				Edges: g.Edges, Nodes: slices.Collect(maps.Values(g.Nodes)),
			}
			f := &graph.Files[0]
			f.Source = []byte("f();g()")
			f.Calls = []syntaxRecord{{Span: Span{0, 3}}, {Span: Span{4, 7}}}
			f.References[0].Kind = pkg.Decorates
			d := fileInputRecord{
				Path: path, Declarations: make([]declarationInput, len(f.Declarations)), References: []referenceRecord{{Included: true}},
				Calls: []callRecord{
					{NameSpan: Span{0, 1}},
					{Ordinal: 1, NameSpan: Span{4, 5}, Origin: pkg.OriginExternal},
				},
			}
			if damage != nil {
				damage(&graph, &d)
			}
			var buf bytes.Buffer
			enc := gob.NewEncoder(&buf)
			for _, item := range []any{graph, resolutionRecord{CallInputs: CallInputs{Plans: []CallPlan{{Paths: g.Scope.Names}}}}, d} {
				if err := enc.Encode(item); err != nil {
					t.Fatal(err)
				}
			}
			limits := Limits{Entities: 100, Relations: 100, Evidence: 100}
			got, err := DecodeCheckpoint(t.Context(), gob.NewDecoder(&buf), AnalysisPlan{}, limits)
			if (err != nil) != (damage != nil) || (got == nil) != (damage != nil) {
				t.Fatalf("decoded=%t, error=%v", got != nil, err)
			}
		})
	}
}

// +case=A real import is only valid as Direct on an eligible site in its document.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestRestoreSiteImports(t *testing.T) {
	const path = "main.ts"
	item := ImportItemRef(path, 0, 0)
	for name, damage := range map[string]func(*Facts, *fileInputRecord){
		"direct": nil,
		"duplicate call import": func(f *Facts, d *fileInputRecord) {
			f.References[0].Kind = CallTargetUse
			d.Calls[0].CalleeReference = 1
		},
		"local call":   func(_ *Facts, d *fileInputRecord) { d.Calls[0].Imported = false },
		"member call":  func(f *Facts, _ *fileInputRecord) { f.Calls[0].Receiver = "obj" },
		"member read":  func(f *Facts, _ *fileInputRecord) { f.References[0].Receiver = "obj" },
		"skipped read": func(_ *Facts, d *fileInputRecord) { d.References[0].Included = false },
	} {
		t.Run(name, func(t *testing.T) {
			f := Facts{Path: path, Calls: []Call{{}}, References: []Reference{{}}}
			d := fileInputRecord{
				Path:       path,
				Calls:      []callRecord{{Owner: -1, Imported: true, StandaloneImport: &item}},
				References: []referenceRecord{{Owner: -1, Included: true, Direct: &item}},
			}
			if damage != nil {
				damage(&f, &d)
			}
			g := NewGraph(NewAnalysisScope(map[string]Facts{path: f}), Limits{})
			g.Reaching = make(map[string]ReachingDefinitions)
			g.Calls = make(map[string][]CallSite)
			g.Nodes[item] = Node{NodeKind: pkg.Import, Location: &SourceLocation{Path: path}}
			if err := d.restore(g, f); (err != nil) != (damage != nil) {
				t.Fatalf("unexpected restore result: %v", err)
			}
		})
	}
}

// +case=Each document occurs once in the ordered program. Bad operands,
// spent work and a precomputed result are rejected at the boundary.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointCallPlan(t *testing.T) {
	g := mergedGraph(t)
	g.Uses = nil
	g.Resolution.Inputs.Plans = []CallPlan{{Name: "fixture", Paths: g.Scope.Names}}
	g.DiscoveryFor("types.ts")
	g.limits = Limits{Entities: 100, Relations: 100, Evidence: 100, TypeSteps: 10, FlowSteps: 10}
	for name, damage := range map[string]func(*resolutionRecord){
		"missing":   func(r *resolutionRecord) { r.Plans = nil },
		"duplicate": func(r *resolutionRecord) { r.Plans = append(r.Plans, CallPlan{Name: "second", Paths: g.Scope.Names}) },
		"unknown operation": func(r *resolutionRecord) {
			r.Plans = []CallPlan{{Operations: []CallOperation{255}, Paths: g.Scope.Names}}
		},
		"duplicate resolution": func(r *resolutionRecord) {
			r.Plans = []CallPlan{{Operations: []CallOperation{ResolveModule, ResolveModule}, Paths: g.Scope.Names}}
		},
		"missing arguments": func(r *resolutionRecord) {
			r.Plans = []CallPlan{{Operations: []CallOperation{ResolveChecked, DispatchInterfaces}, Paths: g.Scope.Names}}
		},
		"wrong operands": func(r *resolutionRecord) {
			r.Plans = []CallPlan{{Operations: []CallOperation{ResolveModule, BindArguments, DispatchInterfaces}, Paths: g.Scope.Names}}
		},
		"flow":   func(r *resolutionRecord) { r.FlowSteps = 11 },
		"types":  func(r *resolutionRecord) { r.TypeSteps = -1 },
		"proofs": func(r *resolutionRecord) { r.Proofs = 101 },
		"operand": func(r *resolutionRecord) {
			r.Names = map[SourceLocation]NameBinding{{Path: "types.ts"}: {Targets: []BindingTarget{{Ref: DeclarationRef("types.ts", 3), Confidence: Exact}}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := g.resolutionRecord()
			damage(&r)
			if err := r.restore(t.Context(), g); err == nil {
				t.Fatal("accepted damaged input")
			}
		})
	}
	for _, site := range []CallSite{{Unbound: UnknownCallee}, {Targets: []UseBinding{{Roles: RoleCall}}}} {
		g.Calls["types.ts"] = []CallSite{site}
		var buf bytes.Buffer
		if err := g.EncodeCheckpoint(t.Context(), gob.NewEncoder(&buf)); err == nil {
			t.Fatal("saved a resolved call")
		}
	}
}

func TestCheckpointRejectsMissingClauseEdge(t *testing.T) {
	g := mergedGraph(t)
	g.Uses = make(map[string][]Use)
	g.Resolution.Inputs.Plans = []CallPlan{{Name: "fixture", Paths: g.Scope.Names}}
	addClause(g, EdgeProof{Key: EdgeKey{Source: DeclarationRef("types.ts", 0), Target: DeclarationRef("types.ts", 1), Kind: pkg.Extends}, Evidence: Evidence{Confidence: Exact}})
	r := g.resolutionRecord()
	if err := r.restore(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	g.Uses["types.ts"][0].Bindings[0].Target = DeclarationRef("types.ts", 0)
	if err := r.restore(t.Context(), g); err == nil {
		t.Fatal("accepted binding with no clause edge")
	}
}

// +case=The saved ordinal distinguishes two callee references at one token.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestRestoreCalleeReference(t *testing.T) {
	const path = "main.ts"
	token := Span{0, 3}
	ref := Reference{Name: "run", Kind: CallTargetUse, Span: token, Owner: -1}
	f := Facts{Path: path, Source: []byte("run()"), References: []Reference{ref, ref}, Calls: []Call{{Name: "run", Span: Span{0, 5}}}}
	g := NewGraph(NewAnalysisScope(map[string]Facts{path: f}), Limits{})
	g.Reaching = make(map[string]ReachingDefinitions)
	g.Calls = make(map[string][]CallSite)
	for i := range f.References {
		if err := g.Bind(f, i, ReferenceBinding{}, 1); err != nil {
			t.Fatal(err)
		}
	}
	d := fileInputRecord{Path: path, Calls: []callRecord{{Owner: -1, NameSpan: token, CalleeReference: 1}}, References: []referenceRecord{{Owner: -1}, {Owner: -1}}}
	if err := d.restore(g, f); err != nil {
		t.Fatal(err)
	}
	if got := g.Calls[path][0].Callee; got != &g.Bindings[0] {
		t.Fatalf("wrong restored binding: %+v", got)
	}
}

// +case=Reject a stale receiver link or a redundant qualifier. A skipped
// receiver can still carry independent namespace evidence on the call.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestRestoreReceiverReference(t *testing.T) {
	const path = "main.ts"
	item := ImportItemRef(path, 0, 0)
	for _, tc := range []struct {
		name                              string
		ordinal                           int
		skip, standalone, computed, valid bool
	}{
		{name: "shared", ordinal: 1, valid: true},
		{name: "skipped", ordinal: 1, skip: true, standalone: true, valid: true},
		{name: "duplicate", ordinal: 1, standalone: true},
		{name: "computed", ordinal: 1, computed: true},
		{name: "argument", ordinal: 2},
		{name: "missing", ordinal: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := Facts{Path: path, Source: []byte("api.save(api)"),
				Calls:      []Call{{Name: "save", Receiver: "api", Span: Span{0, 13}}},
				References: []Reference{{Name: "api", Span: Span{0, 3}}, {Name: "api", Span: Span{9, 12}}}}
			d := fileInputRecord{Path: path,
				Calls:      []callRecord{{Owner: -1, NameSpan: Span{4, 8}, ReceiverReference: tc.ordinal, ComputedReceiver: tc.computed}},
				References: []referenceRecord{{Owner: -1}, {Owner: -1}}}
			if !tc.skip {
				d.References[0] = referenceRecord{Owner: -1, Included: true, Direct: &item}
			}
			if tc.standalone {
				d.Calls[0].StandaloneQualifier = &item
			}
			g := NewGraph(NewAnalysisScope(map[string]Facts{path: f}), Limits{})
			g.Reaching = make(map[string]ReachingDefinitions)
			g.Calls = make(map[string][]CallSite)
			g.Nodes[item] = Node{NodeKind: pkg.Import, Location: &SourceLocation{Path: path}, Binding: &ModuleBinding{Form: FormNamespace}}
			if err := d.restore(g, f); (err == nil) != tc.valid {
				t.Fatalf("unexpected restore result: %v", err)
			}
			if tc.valid && g.Calls[path][0].Qualifier != &item {
				t.Fatal("lost namespace qualifier")
			}
		})
	}
}
