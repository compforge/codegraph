package engine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/analysis/dependency"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

func writeCheckpoint(t *testing.T, snapshot string, docs []Document, opts Options) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteSemanticCheckpoint(t.Context(), &buf, snapshot, docs, opts); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// +case=The writer has enough budget for the language passes but only the reader charges the last direct dependency.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointBudget(t *testing.T) {
	ctx := t.Context()
	docs := []Document{{Path: "a.go", Content: []byte("package a\nvar x int\nfunc caller(){x++; x++; x++}")}}
	_, report, err := Analyze(ctx, "budget", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	n, e := report.Analysis.Relations, report.Analysis.Evidence
	for _, limits := range []AnalysisLimits{{Relations: n - 1}, {Evidence: e - 1}, {Relations: n, Evidence: e}} {
		opts := Options{Resources: ResourcePolicy{Analysis: limits}}
		_, _, want := Analyze(ctx, "budget", docs, opts)
		data := writeCheckpoint(t, "budget", docs, opts)
		got, err := ResumeSemanticIR(ctx, bytes.NewReader(data))
		if limits.Relations == n && limits.Evidence == e {
			if err != nil || want != nil || !reflect.DeepEqual(semanticReport(got.input.Report).Analysis, semanticReport(report).Analysis) {
				t.Fatalf("exact budget: got %v, want %v", err, want)
			}
			continue
		}
		var actual, expected *BuildBudgetError
		if got != nil || !errors.As(err, &actual) || !errors.As(want, &expected) || *actual != *expected || actual.Stage != "analysis" {
			t.Fatalf("budget: got %v, want %v", err, want)
		}
	}
}

// +case=TypeScript flow preparation and Go callback dispatch share one
// allowance. Both entry points reject the same operation on either side
// of the checkpoint and finish at the same exact limit.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointSharedFlowBudget(t *testing.T) {
	ctx := t.Context()
	docs := []Document{
		{Path: "run.go", Content: []byte("package p; func Work(){}; func Run(f func()){f()}; func Main(){Run(Work)}")},
		{Path: "run.ts", Content: []byte("function work() {} const saved = work; saved()")},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := Options{Level: level}
		s, err := Compile(ctx, "mixed", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		total := s.input.Report.Analysis.FlowSteps
		for _, limit := range []int{1, total - 1, total} {
			opts.Resources.Analysis.FlowSteps = limit
			direct, directErr := Compile(ctx, "mixed", docs, opts)
			var buf bytes.Buffer
			var restored *SemanticIR
			err := WriteSemanticCheckpoint(ctx, &buf, "mixed", docs, opts)
			if (limit == 1) != (err != nil) {
				t.Fatalf("%s: unexpected preparation result at %d steps: %v", level, limit, err)
			}
			if err == nil {
				restored, err = ResumeSemanticIR(ctx, &buf)
			}
			if limit == total {
				if directErr != nil || err != nil || direct.input.Report.Analysis.FlowSteps != total || restored.input.Report.Analysis.FlowSteps != total {
					t.Fatalf("%s: expected %d flow steps, direct %v, checkpoint %v", level, total, directErr, err)
				}
				continue
			}
			var a, b *BuildBudgetError
			if direct != nil || restored != nil || !errors.As(directErr, &a) || !errors.As(err, &b) || *a != *b ||
				a.Stage != "analysis" || a.Resource != "FlowSteps" || a.Limit != limit || a.Used > limit || a.Used+a.Adding <= limit {
				t.Fatalf("%s: limit %d, direct %v, checkpoint %v", level, limit, directErr, err)
			}
		}
	}
}

func TestCheckpointErrors(t *testing.T) {
	ctx := t.Context()
	docs := []Document{{Path: "main.ts", Content: []byte("function f() {} f()")}}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	var out bytes.Buffer
	if err := WriteSemanticCheckpoint(ctx, &out, "test", docs, Options{Level: analysis.O0}); err == nil || out.Len() != 0 {
		t.Fatal("checkpoint accepted O0")
	}
	if err := WriteSemanticCheckpoint(cancelled, &out, "test", docs, Options{}); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatal(err)
	}
	if err := WriteSemanticCheckpoint(ctx, &out, "test", docs, Options{Resources: ResourcePolicy{Analysis: AnalysisLimits{Entities: 1}}}); !errors.Is(err, ErrBuildBudget) || out.Len() != 0 {
		t.Fatal(err)
	}
	data := writeCheckpoint(t, "test", docs, Options{})
	if got, err := ResumeSemanticIR(cancelled, bytes.NewReader(data)); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(got, err)
	}
	if got, err := DecodeSemanticIR(ctx, bytes.NewReader(data)); got != nil || err == nil {
		t.Fatal("checkpoint published as completed IR")
	}
	s, err := ResumeSemanticIR(ctx, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	version := bytes.Clone(data)
	version[len(checkpointMagic)-1]++
	for name, invalid := range map[string][]byte{
		"version": version, "full": encodeIR(t, s), "truncated": data[:len(data)-1], "trailing": append(data, 0),
	} {
		if got, err := ResumeSemanticIR(ctx, bytes.NewReader(invalid)); got != nil || err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	h, g := decodeDiscovery(t, data)
	for name, damage := range map[string]func(*checkpointHeader){
		"level":        func(h *checkpointHeader) { h.Level = analysis.O0 },
		"plan":         func(h *checkpointHeader) { h.Level = analysis.O1 },
		"zero budget":  func(h *checkpointHeader) { h.Limits.Relations = 0 },
		"spent budget": func(h *checkpointHeader) { h.Limits.Entities = 1 },
		"counts":       func(h *checkpointHeader) { h.Metadata.Input.Report.Analysis.FlowSteps = -1 },
	} {
		bad := h
		damage(&bad)
		out.Reset()
		if err := writeArtifact(ctx, &out, checkpointMagic, bad, g.EncodeCheckpoint); err != nil {
			t.Fatal(err)
		}
		if got, err := ResumeSemanticIR(ctx, &out); got != nil || err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := WriteSemanticCheckpoint(ctx, io.Discard, "test", []Document{{Path: "../bad"}}, Options{}); err == nil {
		t.Fatal("accepted invalid path")
	}
}

func decodeDiscovery(t *testing.T, data []byte) (checkpointHeader, *ir.Graph) {
	t.Helper()
	ctx := t.Context()
	var h checkpointHeader
	reader, dec, err := readHeader(ctx, bytes.NewReader(data), checkpointMagic, &h)
	if err != nil {
		t.Fatal(err)
	}
	g, err := ir.DecodeCheckpoint(ctx, dec, pipeline.Plan(h.Level), h.Limits.irLimits())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Metadata.checkInput(ctx, reader, g); err != nil {
		t.Fatal(err)
	}
	return h, g
}

// +case=The writer stops before discovery. Resuming discovers uses and refines only unclassified bindings.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointRefinement(t *testing.T) {
	docs := []Document{
		{Path: "a.go", Content: []byte("package p\nfunc get() int { return Item{N:remote}.N }")},
		{Path: "b.go", Content: []byte("package p\ntype Item struct{N int}\nvar remote int")},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		data := writeCheckpoint(t, "snapshot", docs, Options{Level: level})
		_, g := decodeDiscovery(t, data)
		if len(g.Uses["a.go"]) != 0 || len(g.Bindings) == 0 || len(g.Occurrences) != 0 {
			t.Fatalf("expected bindings before discovery, got %+v", g.Uses)
		}
		if err := dependency.DiscoverUses(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		if err := dependency.BindResources(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		check := func(v ir.View, want ir.Role) {
			t.Helper()
			seen := map[string]ir.Role{}
			for u := range v.Uses("a.go") {
				name, _, _ := v.Syntax(u.ID("a.go"))
				if len(u.Bindings) == 1 && (u.Form == ir.NameUse || u.Form == pkg.UsesType) {
					seen[name] = u.Bindings[0].Roles
				}
			}
			if role, ok := seen["remote"]; !ok || role != want || seen["Item"] != ir.RoleType {
				t.Fatalf("%s roles %v, want remote=%v and Item=type", level, seen, want)
			}
		}
		v, err := g.View(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		check(v, 0)
		s, err := ResumeSemanticIR(t.Context(), bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		check(s.view, ir.RoleRead)
	}
}

// +case=Only heritage uses exist in the checkpoint. Missing import diagnostics
// and resource uses appear on resume, with the original source item and finding IDs.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointBeforeDiscovery(t *testing.T) {
	const main = "page.ts"
	docs := []Document{
		{Path: "package.json", Content: []byte(`{"name":"app"}`)},
		{Path: "api.ts", Content: []byte("export class Base {}")},
		{Path: main, Content: []byte(`import {Base, missing} from "./api"
import {locate} from "asset-kit"
export class Page extends Base {}
export function run(s:string) {
  missing()
  s.trim()
  locate(0, "./view.html", import.meta.url)
  return missing
}`)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := Options{Level: level, ResourceReferences: assetRules()}
		data := writeCheckpoint(t, "before discovery", docs, opts)
		h, g := decodeDiscovery(t, data)
		f := g.Scope.Files[main]
		before := g.Uses[main]
		if len(before) != 1 || before[0].Form != pkg.Extends || before[0].Direct == nil || len(before[0].Bindings) != 1 || len(f.ResourceReferences) != 1 {
			t.Fatalf("%s: expected only the bound heritage clause, got %+v", level, before)
		}
		if !reflect.DeepEqual(g.Classification, ir.CallClassification{}) {
			t.Fatal("checkpoint retained classification scratch data")
		}
		if len(g.Calls[main]) != 3 || g.Calls[main][0].Callee == nil || g.Calls[main][0].Callee.Reason != "import_target_unknown" {
			t.Fatalf("%s: missing callee binding: %+v", level, g.Calls[main])
		}
		if g.Scope.Resolution.External != nil || f.Lexical != nil || f.Values == nil || f.Values.Syntax != nil || !g.Resolution.Arguments.Empty() {
			t.Fatal("invalid call resolution inputs")
		}
		missing := ir.ImportItemRef(main, 0, 1)
		call := g.Calls[main][0]
		if f.Calls[call.Ordinal].CalleeReference != call.Callee.Reference+1 || g.BindingFor(g.Discovery[main].References[call.Callee.Reference]) != call.Callee {
			t.Fatalf("%s: restored call and reference do not share the callee binding", level)
		}
		if call.Direct == nil || *call.Direct != missing || call.Direct != g.Discovery[main].References[call.Callee.Reference].Direct || call.Qualifier != nil {
			t.Fatalf("%s: restored call lost its shared direct import: %+v", level, call)
		}
		var read bool
		for i, ref := range f.References {
			if ref.Name == "missing" && ref.UseKind() != ir.CallTargetUse {
				site := g.Discovery[main].References[i]
				if binding := g.BindingFor(site); binding == nil || binding.Reference != i || binding.Reason != "import_target_unknown" {
					t.Fatalf("%s: restored reference %d lost its lexical binding", level, i)
				}
				if site.Direct == nil || *site.Direct != missing {
					t.Fatalf("%s: restored reference %d lost its direct import", level, i)
				}
				read = true
			}
		}
		if !read {
			t.Fatalf("%s: missing standalone read", level)
		}
		node := g.Nodes[missing]
		if node.BoundImport() != nil || node.ImportFailure() != "export_not_bound" {
			t.Fatal("checkpoint must retain the failure without temporary import targets")
		}
		for _, site := range g.Calls[main] {
			if site.Unbound != ir.UncheckedCallee || len(site.Targets) != 0 {
				t.Fatal("premature call resolution", site)
			}
		}
		for finding := range g.Findings() {
			switch finding.Code {
			case "unresolved_call", "unresolved_reference", "resource_not_loaded":
				t.Fatal("premature discovery finding", finding)
			}
		}
		if err := pipeline.Finish(t.Context(), g, h.Limits.irLimits(), pipeline.SemanticIR); err != nil {
			t.Fatal(err)
		}
		findings := slices.Collect(g.Findings())
		seen := map[string]int{}
		for _, u := range g.Uses[main] {
			name, _, _ := u.Syntax(f)
			if name == "locate" && u.Origin == pkg.OriginExternal || name == "trim" && u.Origin == pkg.OriginBuiltin {
				switch u.Form {
				case pkg.Calls:
					seen[name]++
				case ir.CallTargetUse:
					seen[name+" reference"]++
				}
			}
			if u.FindingID == 0 {
				continue
			}
			finding := findings[u.FindingID-1]
			if name == "missing" && (u.Direct == nil || *u.Direct != missing || finding.Reason != "import_target_unknown" || finding.ImportFailure != "export_not_bound") {
				t.Fatal(u, finding)
			}
			if name == "missing" || u.Form == pkg.UsesResource {
				seen[finding.Code]++
			}
		}
		if !reflect.DeepEqual(seen, map[string]int{
			"trim": 1, "trim reference": 1, "locate": 1, "locate reference": 1,
			"unresolved_call": 1, "unresolved_reference": 1, "resource_not_loaded": 1,
		}) {
			t.Fatal(level, seen, findings)
		}
	}
}

// +case=The writer records value sources and the lexical callee. Only the
// reader connects the positional argument and pays for resolving the callback.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointBeforeCallResolution(t *testing.T) {
	docs := []Document{
		{Path: "caller.go", Content: []byte("package p; func Work(){}; func Main(){Run(Work)}")},
		{Path: "api.go", Content: []byte("package p; func Run(f func()){f()}")},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := Options{Level: level}
		ctx := t.Context()
		_, report, err := Analyze(ctx, "call", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		steps := report.Analysis.FlowSteps
		h, g := decodeDiscovery(t, writeCheckpoint(t, "call", docs, opts))
		if len(g.Resolution.Inputs.Plans) != 1 || !slices.Equal(g.Resolution.Inputs.Plans[0].Operations, []ir.CallOperation{ir.ResolveChecked, ir.BindArguments, ir.DispatchInterfaces, ir.DispatchCallbacks}) || !g.Resolution.Arguments.Empty() || len(g.Calls["caller.go"]) != 1 || len(g.Calls["api.go"]) != 1 || g.FlowSteps >= steps-1 {
			t.Fatalf("%s: unexpected plans or flow work: %+v, %d/%d", level, g.Resolution.Inputs.Plans, g.FlowSteps, steps)
		}
		for path, sites := range g.Calls {
			if len(sites[0].Targets) != 0 || sites[0].TargetGap() != ir.UncheckedTarget || sites[0].Level != analysis.O0 {
				t.Fatal(path, sites)
			}
		}
		if err := pipeline.Finish(ctx, g, h.Limits.irLimits(), pipeline.SemanticIR); err != nil {
			t.Fatal(err)
		}
		var got []ir.UseBinding
		for _, use := range g.Uses["api.go"] {
			if use.Form == pkg.Calls {
				got = append(got, use.Bindings...)
			}
		}
		if len(got) != 1 || got[0].Basis != "callable_argument" || got[0].Location == nil || got[0].Location.Path != "caller.go" || g.FlowSteps != steps {
			t.Fatalf("%s: unexpected callback %+v, steps %d/%d", level, got, g.FlowSteps, steps)
		}
		opts.Resources.Analysis.FlowSteps = steps - 1
		data := writeCheckpoint(t, "call", docs, opts)
		_, _, direct := Analyze(ctx, "call", docs, opts)
		result, resumed := ResumeSemanticIR(ctx, bytes.NewReader(data))
		var a, b *BuildBudgetError
		if result != nil || !errors.As(direct, &a) || !errors.As(resumed, &b) || *a != *b || a.Resource != "FlowSteps" {
			t.Fatalf("%s: short flow budget: direct %v, resumed %v", level, direct, resumed)
		}
	}
}

// +case=Subclasses share a method but only three prototypes replace it.
// Replaying the same bytes must charge the same lookup work, including
// the operation that first exceeds a tight budget.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointClassWriteBudget(t *testing.T) {
	const run = `import {A,B,C,D,replacement} from '../api/model'
export function run() {
  A.prototype.save = replacement
  B.prototype.save = replacement
  C.prototype.save = replacement
  new A().save()
  new B().save()
  new C().save()
  new D().save()
}`
	docs := []Document{
		{Path: "api/model.js", Content: []byte(`export function replacement() {}
export class Base {save(){}}
export class A extends Base {}
export class B extends Base {}
export class C extends Base {}
export class D extends Base {}`)},
		{Path: "app/run.js", Content: []byte(run)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			ctx := t.Context()
			opts := Options{Level: level}
			baseline, err := Compile(ctx, "prototype", docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			total := baseline.input.Report.Analysis.FlowSteps
			check := func(s *SemanticIR) {
				t.Helper()
				if got := s.input.Report.Analysis.FlowSteps; got != total {
					t.Fatalf("flow steps %d, want %d", got, total)
				}
				var calls []string
				for e := range s.view.SourceEdges() {
					if e.Kind == pkg.Calls && e.Path == "app/run.js" && s.view.Info(e.Target).QualifiedName == "Base.save" {
						calls = append(calls, run[e.Span.Start:e.Span.End])
					}
				}
				if len(calls) != 1 || calls[0] != "new D().save()" {
					t.Fatalf("unexpected Base.save calls %v", calls)
				}
			}
			check(baseline)
			for _, limit := range []int{total, total - 1} {
				opts.Resources.Analysis.FlowSteps = limit
				data := writeCheckpoint(t, "prototype", docs, opts)
				direct, err := Compile(ctx, "prototype", docs, opts)
				var want *BuildBudgetError
				if limit == total {
					if err != nil {
						t.Fatal(err)
					}
					check(direct)
				} else if direct != nil || !errors.As(err, &want) || want.Stage != "analysis" ||
					want.Resource != "FlowSteps" || want.Limit != limit || want.Used+want.Adding != total {
					t.Fatalf("short budget %d: %v", limit, err)
				}
				for i := range 16 {
					restored, err := ResumeSemanticIR(ctx, bytes.NewReader(data))
					if limit == total {
						if err != nil {
							t.Fatalf("replay %d at %d steps: %v", i, total, err)
						}
						check(restored)
						continue
					}
					var got *BuildBudgetError
					if restored != nil || !errors.As(err, &got) || *got != *want {
						t.Fatalf("replay %d at %d steps: got %v, want %v", i, limit, err, want)
					}
				}
			}
		})
	}
}

// +case=Language queries finish before the checkpoint. Resuming and publishing
// the same facts twice require no live provider or SDK.
// +link=component://docs/engine.md
func TestEngineExtensionLifetime(t *testing.T) {
	ctx := t.Context()
	docs := []Document{{Path: "app.ts", Content: []byte("export function run(x: any) { x.save() }")}}
	var batches int
	provider := func(_ context.Context, _ pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
		batches++
		if len(sites) != 1 || sites[0].Name != "save" {
			return nil, errors.New("expected a single query for save")
		}
		return map[pkg.MemberSite]pkg.ReceiverType{sites[0]: {MemberOrigin: pkg.OriginExternal}}, nil
	}
	opts := Options{Level: analysis.O0, Components: []pkg.Component{{Root: ".", TypeScriptProvider: provider}}}
	if _, _, err := Analyze(ctx, "structure", docs, opts); err != nil || batches != 0 {
		t.Fatalf("O0 batches=%d error=%v", batches, err)
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		batches = 0
		opts.Level = level
		data := writeCheckpoint(t, "checked", docs, opts)
		if batches != 1 {
			t.Fatalf("%s queried %d times", level, batches)
		}
		compiled, err := ResumeSemanticIR(ctx, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			graph, err := compiled.Publish(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if batches != 1 || graph.Report().Analysis.Level != level {
				t.Fatalf("%s publication queried %d times", level, batches)
			}
		}
	}
}

// +case=The namespace qualifier borrows the receiver's import after replay.
// The selected member and an imported instance retain distinct evidence.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointReceiverReference(t *testing.T) {
	docs := []Document{
		{Path: "main.ts", Content: []byte("import * as api from './api'; import {client} from './client'; api.save(); client.send(); api['read']()")},
		{Path: "main.py", Content: []byte("import api\napi.save()\n")},
		{Path: "main.go", Content: []byte("package main\nimport api \"example.org/api\"\nfunc run(){api.Save()}")},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		_, g := decodeDiscovery(t, writeCheckpoint(t, "receiver", docs, Options{Level: level}))
		for _, doc := range docs {
			path := doc.Path
			f := g.Scope.Files[path]
			site := g.Calls[path][0]
			call := f.Calls[site.Ordinal]
			if call.ReceiverReference == 0 || call.ReceiverReference == call.CalleeReference || f.References[call.ReceiverReference-1].Name != "api" {
				t.Fatalf("%s %s: missing receiver link: %+v", level, path, call)
			}
			ref := g.Discovery[path].References[call.ReceiverReference-1]
			if site.Direct != nil || site.Qualifier == nil || site.Qualifier != ref.Direct {
				t.Fatalf("%s %s: receiver=%+v call=%+v", level, path, ref, site)
			}
		}
		calls, syntax := g.Calls["main.ts"], g.Scope.Files["main.ts"].Calls
		if syntax[calls[1].Ordinal].ReceiverReference == 0 || calls[1].Qualifier != nil || syntax[calls[2].Ordinal].ReceiverReference != 0 || calls[2].Qualifier != nil {
			t.Fatalf("%s: unexpected instance or computed receiver: %+v", level, calls)
		}
	}
}
