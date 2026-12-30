package codegraph_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

type documentsByPath map[string]codegraph.Document

func (docs documentsByPath) ReadDocument(_ context.Context, path string) (codegraph.Document, error) {
	d, ok := docs[path]
	if !ok {
		return codegraph.Document{}, codegraph.ErrDocumentNotFound
	}
	return d, nil
}

// +case=A queued request can be canceled or time out while the active stream keeps its publication.
// +link=component://docs/analysis.md#分批发布
func TestSessionCancellationWhileWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := codegraph.NewSession(analysis.Snapshot{ID: "example"}, documentsByPath{}, codegraph.Options{})
		if err != nil {
			t.Fatal(err)
		}
		req := analysis.Request{Goal: analysis.All}
		entered, resume := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, _, err := s.Stream(t.Context(), req, func(*codegraph.Graph, analysis.Report) {
				close(entered)
				<-resume
			})
			done <- err
		}()
		<-entered
		for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			returned := make(chan struct{})
			go func() {
				defer close(returned)
				g, report, err := s.Analyze(ctx, req)
				if !errors.Is(err, want) || g != nil || report.Status != analysis.Failed {
					t.Errorf("queued request: graph=%v report=%+v err=%v, want %v", g, report, err, want)
				}
			}()
			synctest.Wait()
			if want == context.Canceled {
				cancel()
			} else {
				time.Sleep(time.Second)
			}
			synctest.Wait()
			select {
			case <-returned:
			default:
				t.Errorf("queued request did not return on %v", want)
			}
			cancel()
		}
		close(resume)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if _, r, err := s.Analyze(t.Context(), req); err != nil || r.Status != analysis.Complete {
			t.Fatalf("subsequent request: %+v, %v", r, err)
		}
		s.Release()
	})
}

// +case=The All goal converges to the explicit graph for either one or several publications.
// +link=component://docs/engine.md#会话与单次分析
func TestSessionAndExplicitAnalysisAgree(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "app/main.go", Content: []byte("package main\nimport \"example.org/demo/lib\"\nfunc main(){ lib.Run() }")},
		{Path: "lib/run.go", Content: []byte("package lib\nfunc Run(){}")},
	}
	opts := codegraph.Options{ModulePath: "example.org/demo"}
	// Keep lib.Run outside the first two publications of the larger schedule.
	for i := range 7 {
		docs = append(docs, codegraph.Document{Path: fmt.Sprintf("app/part%d.go", i), Content: []byte("package main")})
	}
	snap := analysis.Snapshot{ID: "demo"}
	src := documentsByPath{}
	for _, d := range docs {
		snap.Documents = append(snap.Documents, d.Path)
		src[d.Path] = d
	}
	s, err := codegraph.NewSession(snap, src, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	want, _, err := codegraph.Analyze(t.Context(), snap.ID, docs, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(want.DirectoryDependencies()) == 0 {
		t.Fatal("missing cross-directory dependency")
	}
	for size, publications := range map[int]int{1: 3, 2: 3, len(docs): 1} {
		req := analysis.Request{Goal: analysis.All, InitialBatchSize: size}
		count := 0
		got, r, err := s.Stream(t.Context(), req, func(*codegraph.Graph, analysis.Report) { count++ })
		if err != nil || r.Status != analysis.Complete || count != publications {
			t.Fatalf("batch size %d: publications=%d report=%+v err=%v", size, count, r, err)
		}
		if !reflect.DeepEqual(got.Nodes(), want.Nodes()) || !reflect.DeepEqual(got.Relations(), want.Relations()) ||
			!reflect.DeepEqual(got.DocumentDependencies(), want.DocumentDependencies()) ||
			!reflect.DeepEqual(got.DirectoryDependencies(), want.DirectoryDependencies()) {
			t.Errorf("batch size %d changed the published graph", size)
		}
	}
}
