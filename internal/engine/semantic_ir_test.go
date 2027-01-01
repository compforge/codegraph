package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/backend/inspect"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=A process with only the analyzed artifact reconstructs the original
// publication, source queries and all three levels, without running a parser.
// +link=component://docs/ir/README.md#跨进程复用
func TestSemanticIRRoundTrip(t *testing.T) {
	if stage := os.Getenv("CODEGRAPH_IR_CHILD"); stage != "" {
		parseObserver = func(name string) { t.Errorf("unexpected parse of %s", name) }
		defer func() { parseObserver = nil }()
		if stage == "resume" {
			s, err := ResumeSemanticIR(t.Context(), os.Stdin)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile("result", encodeIR(t, s), 0600); err != nil {
				t.Fatal(err)
			}
			return
		}
		s, err := DecodeSemanticIR(t.Context(), os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		g, err := s.Publish(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("result", publicationBytes(t, g, s.view), 0600); err != nil {
			t.Fatal(err)
		}
		return
	}
	const src = `import { Item } from "../model/item"
import { locate } from "asset-kit"
/** 渲染 */
export function render(
  v: Item
) {
  const local = v.title
  return [local,v.id,locate(0,'./view.html',import.meta.url),missing()]
}`
	docs := []Document{
		{Path: "model/item.ts", Content: []byte("export interface Item { title:string }\nexport interface Item { id:number }")},
		{Path: "src/run.ts", Content: []byte(src)},
		{Path: "src/child.ts", Content: []byte("import {Base} from '../model/base'; export class Child extends Base {}; export function make(){return new Base()}")},
		{Path: "model/base.ts", Content: []byte("export class Base { constructor(){} }")},
		{Path: "src/closure.go", Content: []byte("package src\nfunc outer() func() int { x := 2; return func() int { return x } }")},
		{Path: "api/job.ts", Content: []byte("export function run(fn:()=>void){fn()}")},
		{Path: "app/main.ts", Content: []byte("import {run} from '../api/job'; function load(){}; export function main(){run(load)}")},
		{Path: "src/partial.ts", Content: []byte(`import {missing} from "../model/base"; export function partial(){missing(); return missing}`)},
		{Path: "src/dec.py", Content: []byte("def mark(fn): return fn\n@mark\ndef render(): return len([])\n")},
		{Path: "src/run.go", Content: []byte("package src; type ID int; func run(){ _ = ID(outer()()); missing.Send() }")},
		{Path: "src/interface.go", Content: []byte("package src; type Sink interface{Send()}; func invoke(s Sink, f func()){s.Send(); f()}")},
		{Path: "src/client.go", Content: []byte("package src; type Client struct{}; func(Client) Send(){}; func work(){}; func boot(){invoke(Client{},work)}")},
		{Path: "parent.py", Content: []byte("class Base:\n    def call(self): pass\n")},
		{Path: "child.py", Content: []byte("from parent import Base\nclass Child(Base): pass\ndef start(x: Child): x.call()\n")},
		{Path: "src/view.html", Content: []byte("π")},
		{Path: "src/link", Symlink: "view.html"},
		{Path: "src/missing", Symlink: "absent"},
		{Path: "deps/external", Gitlink: strings.Repeat("a", 40)},
		{Path: "bad/broken.go", Content: []byte("package app\nfunc broken( {")},
		{Path: "package.json", Content: []byte(`{"name":"example","version":"1.0.1"}`)},
	}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			opts := Options{Level: level, ResourceReferences: assetRules(), TagRules: append(BuiltinTagRules(), TagRule{Name: "custom", Pattern: "^(src|bad|bad/broken.go)$"})}
			want, _, err := Analyze(t.Context(), "roundtrip", docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			s, err := Compile(t.Context(), "roundtrip", docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			if level == analysis.O2 && !slices.ContainsFunc(want.Relations(), func(r pkg.Relation) bool {
				return r.Kind == pkg.Calls && r.Location.Path == "api/job.ts" && len(r.Evidence) > 0 &&
					r.Evidence[0].Location != nil && r.Evidence[0].Location.Path == "app/main.ts"
			}) {
				t.Fatal("missing cross-file call evidence")
			}
			if level != analysis.O0 {
				for _, proof := range []struct{ path, basis string }{
					{"src/interface.go", "interface_argument"},
					{"src/interface.go", "callable_argument"},
					{"child.py", "inherited_method"},
					{"src/child.ts", "constructor_implementation"},
				} {
					if !slices.ContainsFunc(want.Relations(), func(r pkg.Relation) bool {
						return r.Kind == pkg.Calls && r.Location.Path == proof.path && slices.ContainsFunc(r.Evidence, func(e pkg.Evidence) bool { return e.Basis == proof.basis })
					}) {
						t.Fatalf("%s: missing %s proof", proof.path, proof.basis)
					}
				}
			}
			expected := publicationBytes(t, want, s.view)
			direct, err := s.Publish(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(expected, publicationBytes(t, direct, s.view)) {
				t.Fatal("retained SemanticIR and immediate Analyze published different graphs")
			}
			check := func(data []byte) {
				t.Helper()
				got := runIRChild(t, "publish", data)
				if !bytes.Equal(expected, got) {
					i := 0
					for i < min(len(got), len(expected)) && got[i] == expected[i] {
						i++
					}
					t.Fatalf("publication mismatch at %d: want %.240s, got %.240s", i, expected[i:], got[i:])
				}
			}
			check(encodeIR(t, s))
			if level != analysis.O0 {
				check(runIRChild(t, "resume", writeCheckpoint(t, "roundtrip", docs, opts)))
			}
		})
	}
}

// Each child sees only its input artifact and an empty working directory.
func runIRChild(t *testing.T, stage string, data []byte) []byte {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestSemanticIRRoundTrip$")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "CODEGRAPH_IR_CHILD="+stage)
	cmd.Stdin = bytes.NewReader(data)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", stage, err, output)
	}
	got, err := os.ReadFile(filepath.Join(cmd.Dir, "result"))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func encodeIR(t *testing.T, s *SemanticIR) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := s.Encode(t.Context(), &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func publicationBytes(t *testing.T, g *graph.Graph, v ir.View) []byte {
	t.Helper()
	report := g.Report()
	report.Analysis.Duration, report.Selection.Duration, report.Publication.Duration = 0, 0, 0
	rows := []any{}
	for _, q := range []string{
		"MATCH (:Function)-[r:uses_type]->(:Interface) RETURN r ORDER BY r.id",
		"MATCH (:Document)-[r:depends_on]->(:Document) RETURN r ORDER BY r.id",
		"MATCH (:Directory)-[r:depends_on]->(:Directory) RETURN r ORDER BY r.id",
	} {
		rows = append(rows, query(t, g, q, nil))
	}
	var uses [][]inspect.Match
	for _, path := range slices.Sorted(v.Paths()) {
		for _, span := range v.UseSpans(path) {
			uses = append(uses, inspect.At(v, path, span.Start))
		}
	}
	b, err := json.Marshal([]any{g.Nodes(), g.Relations(), report, rows, uses, slices.Collect(v.Bindings()), v.SymbolOf(ir.DeclarationRef("model/item.ts", 0))})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSemanticIRReselect(t *testing.T) {
	docs := []Document{
		{Path: "a.ts", Content: []byte("import {make} from './b'; export function run(){ const x=make().id; return x }")},
		{Path: "b.ts", Content: []byte("export function make(){ return {id:1} }")},
		{Path: "link", Symlink: "missing"},
	}
	opts := Options{Admission: &AdmissionPolicy{NodeKinds: []pkg.NodeKind{}}, MaxResultRows: 1}
	s, err := Compile(t.Context(), "select", docs, opts)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeSemanticIR(t.Context(), bytes.NewReader(encodeIR(t, s)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if g, err := restored.Publish(ctx, nil); g != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(g, err)
	}
	for _, policy := range []*AdmissionPolicy{nil, AnalysisAdmission(), {}, nil} {
		got, err := restored.Publish(t.Context(), policy)
		if err != nil {
			t.Fatal(err)
		}
		wantOpts := opts
		if policy != nil {
			wantOpts.Admission = &AdmissionPolicy{NodeKinds: policy.NodeKinds, GlobalVariablesOnly: policy.GlobalVariablesOnly, IncludeDependencyBridges: policy.IncludeDependencyBridges}
		}
		want, _, err := Analyze(t.Context(), "select", docs, wantOpts)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Nodes(), want.Nodes()) || !reflect.DeepEqual(got.Relations(), want.Relations()) || !reflect.DeepEqual(got.Report().Gaps(), want.Report().Gaps()) {
			t.Fatalf("policy %+v: publication mismatch", policy)
		}
		if policy != nil {
			if _, err := got.Query(t.Context(), "MATCH (n) RETURN n", nil); !errors.Is(err, ErrQueryBudget) {
				t.Fatalf("query budget: %v", err)
			}
		}
	}
}

func TestSemanticIRErrors(t *testing.T) {
	ctx := t.Context()
	doc := Document{Path: "a.go", Content: []byte("package a\nfunc run(){}")}
	for _, docs := range [][]Document{
		{{Path: "../x"}},
		{{Path: "a", Symlink: "other"}, {Path: "a/b"}},
	} {
		if s, err := Compile(ctx, "bad", docs, Options{}); s != nil || err == nil {
			t.Fatalf("accepted invalid documents %v", docs)
		}
	}
	if _, err := Compile(ctx, "bad", []Document{doc, {Path: doc.Path, Symlink: "other"}}, Options{}); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatal(err)
	}

	// The duplicate only consumes one slot. Publication may fail independently.
	s, err := Compile(ctx, "limited", []Document{doc, doc}, Options{MaxDocuments: 1, Resources: ResourcePolicy{MaxNodes: 1}})
	if err != nil {
		t.Fatal(err)
	}
	data := encodeIR(t, s)
	restored, err := DecodeSemanticIR(ctx, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if g, err := restored.Publish(ctx, nil); g != nil || !errors.Is(err, ErrBuildBudget) {
		t.Fatal(g, err)
	}
	g, err := restored.Publish(ctx, &AdmissionPolicy{NodeKinds: []pkg.NodeKind{}})
	if err != nil || len(g.Nodes()) != 0 {
		t.Fatal(g, err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Compile(cancelled, "cancel", nil, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := s.Encode(cancelled, &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := DecodeSemanticIR(cancelled, bytes.NewReader(data)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	version := bytes.Clone(data)
	version[len(semanticIRHeader)-1]++
	s.input.SelectionSteps = 0
	for name, invalid := range map[string][]byte{
		"version": version, "short header": data[:2], "truncated": data[:len(data)-1],
		"trailing": append(data, 0), "metadata": encodeIR(t, s),
	} {
		if got, err := DecodeSemanticIR(ctx, bytes.NewReader(invalid)); got != nil || err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

// +case=Failed parses retain their diagnostics without consuming admission
// capacity, even when earlier documents have already exhausted the budget.
// +link=component://docs/ir/README.md#跨进程复用
func TestSemanticIRAdmission(t *testing.T) {
	good := Document{Path: "a.go", Content: []byte("package a\nfunc Work() {}\n")}
	bad := Document{Path: "bad.ts", Content: []byte("function {")}
	for _, tc := range []struct {
		name string
		docs []Document
		opts Options
	}{
		{"documents-first", []Document{bad, good}, Options{MaxDocuments: 1}},
		{"documents-last", []Document{good, bad}, Options{MaxDocuments: 1}},
		{"bytes-first", []Document{bad, good}, Options{MaxSourceBytes: int64(len(good.Content))}},
		{"bytes-last", []Document{good, bad}, Options{MaxSourceBytes: int64(len(good.Content))}},
		{"failed-only", []Document{bad}, Options{MaxSourceBytes: 1}},
		{"empty", nil, Options{Level: analysis.O1, MaxQueryHops: 2, MaxResultRows: 3, MaxResultBytes: 128}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.Resources.Concurrency = 1
			want, report, err := Analyze(t.Context(), "admission", tc.docs, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(tc.docs) > 0 && (len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != "parse_error") {
				t.Fatalf("missing parse error: %+v", report)
			}
			s, err := Compile(t.Context(), "admission", tc.docs, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := DecodeSemanticIR(t.Context(), bytes.NewReader(encodeIR(t, s)))
			if err != nil {
				t.Fatal(err)
			}
			resumed, err := ResumeSemanticIR(t.Context(), bytes.NewReader(writeCheckpoint(t, "admission", tc.docs, tc.opts)))
			if err != nil {
				t.Fatal(err)
			}
			for _, source := range []*SemanticIR{s, restored, resumed} {
				got, err := source.Publish(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got.Nodes(), want.Nodes()) || !reflect.DeepEqual(got.Relations(), want.Relations()) ||
					!reflect.DeepEqual(semanticReport(got.Report()), semanticReport(report)) || source.input.queryOptions() != s.input.queryOptions() {
					t.Fatalf("admission mismatch: got %+v, want %+v", got.Report(), report)
				}
			}
		})
	}
}

// +case=A successful binding, a missed target and a dynamic boundary coexist.
// The on-demand success list must survive serialization and match the summary.
// +link=component://docs/analysis.md#分析备注
func TestAnalysisRemarks(t *testing.T) {
	docs := []Document{
		{Path: "lib.ts", Content: []byte(`export function work() {}`)},
		{Path: "app.ts", Content: []byte(`import {work} from "./lib"
export function run(input: any) { work(); input.save(); missing() }`)},
	}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			ir, err := Compile(t.Context(), "remarks", docs, Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := DecodeSemanticIR(t.Context(), bytes.NewReader(encodeIR(t, ir)))
			if err != nil {
				t.Fatal(err)
			}
			graph, err := decoded.Publish(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			report := graph.Report()
			var passed int
			for _, path := range report.Documents {
				uses := slices.Collect(decoded.Passed(path))
				if !slices.Equal(uses, slices.Collect(ir.Passed(path))) {
					t.Fatal("resolved sites changed in transit")
				}
				for _, u := range uses {
					if u.Location.Path != path || u.Status != pkg.StatusResolved {
						t.Fatal(u)
					}
					passed++
				}
			}
			r := report.Remarks
			if passed != r.Passed || len(report.Diagnostics) != 0 {
				t.Fatalf("resolved %d, report %+v", passed, report)
			}
			if level == analysis.O0 {
				if passed != 0 || len(report.Gaps()) != 0 {
					t.Fatal(report)
				}
				return
			}
			if passed == 0 || len(r.Missed) != 1 || r.Missed[0].Message != "missing" ||
				len(r.Analysis) != 1 || r.Analysis[0].Reason != "dynamic_receiver" {
				t.Fatalf("remarks %+v", r)
			}
			r.Missed[0].Message = ""
			r.Analysis[0].Message = ""
			if next := graph.Report(); next.Remarks.Missed[0].Message == "" || next.Remarks.Analysis[0].Message == "" {
				t.Fatal("report shares remarks with graph")
			}
		})
	}
}

// +case=Republishing the same IR projects initializer findings through the selected dependency owner.
// +link=component://docs/admission.md#局部绑定与依赖归属
func TestFindingOwnerProjection(t *testing.T) {
	docs := []Document{{Path: "main.ts", Content: []byte(`export function run() { const value = missing(); return value }`)}}
	s, err := Compile(t.Context(), "initializer", docs, Options{Level: analysis.O2})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeSemanticIR(t.Context(), bytes.NewReader(encodeIR(t, s)))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		policy *AdmissionPolicy
		owner  string
	}{
		{nil, "value"},
		{AnalysisAdmission(), "run"},
		{&AdmissionPolicy{NodeKinds: []pkg.NodeKind{pkg.DocumentNodeKind}}, ""},
		{nil, "value"},
	} {
		g, err := decoded.Publish(t.Context(), tc.policy)
		if err != nil {
			t.Fatal(err)
		}
		gaps := g.Report().Gaps()
		if len(gaps) != 1 || gaps[0].Message != "missing" {
			t.Fatalf("owner=%q: gaps=%+v", tc.owner, gaps)
		}
		id := gaps[0].OwnerID
		if tc.owner == "" {
			if id != "" {
				t.Fatalf("omitted declaration retained ID %q", id)
			}
			continue
		}
		if owner, ok := g.Node(id); !ok || owner.Name != tc.owner {
			t.Fatalf("owner=%q, want %q, gaps=%+v", owner.Name, tc.owner, gaps)
		}
	}
}
