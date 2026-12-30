package codegraph

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Tracing a direct build and replaying its checkpoint expose the
// same call evidence. The observer never becomes part of the artifact.
// +link=component://docs/compiler/pipeline.md#阶段验证与调试
func TestCompilerDebug(t *testing.T) {
	docs := []Document{
		{Path: "caller.go", Content: []byte("package p; func Main(){Run()} // private comment")},
		{Path: "api.go", Content: []byte("package p; func Run(){}")},
	}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			opts := Options{Level: level}
			plain, report, err := Analyze(t.Context(), "debug", docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			var trace, dump bytes.Buffer
			ctx := WithCompilerDebug(t.Context(), CompilerDebug{VerifyPhases: true, Trace: &trace, Dump: &dump, DumpAfter: "call resolution", Path: "caller.go"})
			direct, traced, err := Analyze(ctx, "debug", docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(plain.Relations(), direct.Relations()) || !reflect.DeepEqual(plain.Nodes(), direct.Nodes()) || report.Analysis.TypeSteps != traced.Analysis.TypeSteps || report.Analysis.FlowSteps != traced.Analysis.FlowSteps {
				t.Fatal("debugging changed the graph or work budget")
			}
			if !strings.Contains(trace.String(), `phase="declaration analysis" pass="declarations"`) || !strings.Contains(trace.String(), "duration=") || !strings.Contains(trace.String(), "entities=+") {
				t.Fatal(trace.String())
			}
			if level == analysis.O0 {
				if dump.Len() != 0 || strings.Contains(trace.String(), "call resolution") {
					t.Fatal("O0 ran call resolution")
				}
				return
			}
			if !strings.Contains(trace.String(), `phase="call resolution" pass="calls" unit="go"`) || !strings.Contains(trace.String(), "type_steps=") {
				t.Fatal(trace.String())
			}
			want := dump.String()
			if strings.Count(want, "--- ") != 1 || !strings.Contains(want, `call "Run" -> "api.go#Run[0]"`) || strings.Contains(want, "api.go:") || strings.Contains(want, "private comment") {
				t.Fatal(want)
			}
			trace.Reset()
			dump.Reset()
			var buf bytes.Buffer
			if err := WriteSemanticCheckpoint(ctx, &buf, "debug", docs, opts); err != nil {
				t.Fatal(err)
			}
			if dump.Len() != 0 || !strings.Contains(trace.String(), "verify call inputs") || strings.Contains(trace.String(), "call resolution") {
				t.Fatal(trace.String())
			}
			trace.Reset()
			if _, err := ResumeSemanticIR(ctx, &buf); err != nil {
				t.Fatal(err)
			}
			if dump.String() != want || strings.Contains(trace.String(), "declaration analysis") || !strings.Contains(trace.String(), "dependency finalization") {
				t.Fatalf("dump=%s trace=%s", dump.String(), trace.String())
			}
		})
	}
}

type failingDebugWriter struct{}

func (failingDebugWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCompilerDebugOutputFailure(t *testing.T) {
	for _, cfg := range []CompilerDebug{{Trace: failingDebugWriter{}}, {Dump: failingDebugWriter{}}} {
		ctx := WithCompilerDebug(t.Context(), cfg)
		g, _, err := Analyze(ctx, "debug", []Document{{Path: "a.py", Content: []byte("f()")}}, Options{})
		if g != nil || !errors.Is(err, io.ErrClosedPipe) || !strings.Contains(err.Error(), "declaration analysis") {
			t.Fatalf("graph=%v err=%v", g, err)
		}
	}
}
