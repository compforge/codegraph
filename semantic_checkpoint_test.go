package codegraph

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/pass/pipeline"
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
// +link=component://docs/ir.md#恢复依赖分析
func TestCheckpointBudget(t *testing.T) {
	ctx := t.Context()
	docs := []Document{{Path: "a.go", Content: []byte("package a\nvar x int\nfunc caller(){x++; x++; x++}")}}
	_, report, err := Build(ctx, "budget", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	n, e := report.Analysis.Relations, report.Analysis.Evidence
	for _, limits := range []AnalysisLimits{{Relations: n - 1}, {Evidence: e - 1}, {Relations: n, Evidence: e}} {
		opts := Options{Analysis: limits}
		_, _, want := Build(ctx, "budget", docs, opts)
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

func TestCheckpointErrors(t *testing.T) {
	ctx := t.Context()
	docs := []Document{{Path: "main.ts", Content: []byte("function f() {} f()")}}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	var out bytes.Buffer
	if err := WriteSemanticCheckpoint(ctx, &out, "test", docs, Options{Level: O0}); err == nil || out.Len() != 0 {
		t.Fatal("checkpoint accepted O0")
	}
	if err := WriteSemanticCheckpoint(cancelled, &out, "test", docs, Options{}); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatal(err)
	}
	if err := WriteSemanticCheckpoint(ctx, &out, "test", docs, Options{Analysis: AnalysisLimits{Entities: 1}}); !errors.Is(err, ErrBuildBudget) || out.Len() != 0 {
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
	for name, invalid := range map[string][]byte{"version": version, "full": encodeIR(t, s), "truncated": data[:len(data)-1], "trailing": append(data, 0)} {
		if got, err := ResumeSemanticIR(ctx, bytes.NewReader(invalid)); got != nil || err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	var h checkpointHeader
	_, dec, err := readHeader(ctx, bytes.NewReader(data), checkpointMagic, &h)
	if err != nil {
		t.Fatal(err)
	}
	g, err := ir.DecodeCheckpoint(ctx, dec, pipeline.Plan(h.Level), h.Limits.irLimits())
	if err != nil {
		t.Fatal(err)
	}
	for name, damage := range map[string]func(*checkpointHeader){
		"level":        func(h *checkpointHeader) { h.Level = O0 },
		"plan":         func(h *checkpointHeader) { h.Level = O1 },
		"zero budget":  func(h *checkpointHeader) { h.Limits.Relations = 0 },
		"spent budget": func(h *checkpointHeader) { h.Limits.Entities = 1 },
		"counts":       func(h *checkpointHeader) { h.Metadata.Input.Report.Analysis.FlowSteps = -1 },
	} {
		bad := h
		damage(&bad)
		out.Reset()
		if err := writeArtifact(ctx, &out, checkpointMagic, bad, g.View()); err != nil {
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

// +case=Go has classified the type operand, while shared reads and navigation still await the next process.
// +link=component://docs/ir.md#恢复依赖分析
func TestCheckpointRefinement(t *testing.T) {
	docs := []Document{
		{Path: "a.go", Content: []byte("package p\nfunc get() int { return Item{N:remote}.N }")},
		{Path: "b.go", Content: []byte("package p\ntype Item struct{N int}\nvar remote int")},
	}
	for _, level := range []AnalysisLevel{O1, O2} {
		data := writeCheckpoint(t, "snapshot", docs, Options{Level: level})
		var h checkpointHeader
		_, dec, err := readHeader(t.Context(), bytes.NewReader(data), checkpointMagic, &h)
		if err != nil {
			t.Fatal(err)
		}
		g, err := ir.DecodeCheckpoint(t.Context(), dec, pipeline.Plan(level), h.Limits.irLimits())
		if err != nil {
			t.Fatal(err)
		}
		check := func(v ir.View, want ir.Role) {
			t.Helper()
			seen := map[string]ir.Role{}
			for u := range v.Uses("a.go") {
				name, _, _ := v.Syntax("a.go", u.UseSite)
				if len(u.Bindings) == 1 && (u.Form == ir.NameUse || u.Form == UsesType) {
					seen[name] = u.Bindings[0].Roles
				}
			}
			if role, ok := seen["remote"]; !ok || role != want || seen["Item"] != ir.RoleType {
				t.Fatalf("%s roles %v, want remote=%v and Item=type", level, seen, want)
			}
		}
		check(g.View(), 0)
		s, err := ResumeSemanticIR(t.Context(), bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		check(s.view, ir.RoleRead)
	}
}
