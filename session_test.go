package codegraph_test

import (
	"context"
	"errors"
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
		req := analysis.Request{Roots: analysis.AllDocuments()}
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

// +case=AllDocuments converges to the explicit graph for either one or several publications.
// +link=component://docs/engine.md#会话与单次分析
func TestSessionAndExplicitAnalysisAgree(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "app/main.go", Content: []byte("package main\nimport \"example.org/demo/lib\"\nfunc main(){ lib.Run() }")},
		{Path: "lib/run.go", Content: []byte("package lib\nfunc Run(){}")},
	}
	opts := codegraph.Options{ModulePath: "example.org/demo"}
	snap := analysis.Snapshot{ID: "demo", Documents: []string{docs[0].Path, docs[1].Path}}
	src := documentsByPath{docs[0].Path: docs[0], docs[1].Path: docs[1]}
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
	for _, size := range []int{1, 2} {
		req := analysis.Request{Roots: analysis.AllDocuments(), InitialBatchSize: size}
		count := 0
		got, r, err := s.Stream(t.Context(), req, func(*codegraph.Graph, analysis.Report) { count++ })
		if err != nil || r.Status != analysis.Complete || count != len(docs)/size {
			t.Fatalf("batch size %d: publications=%d report=%+v err=%v", size, count, r, err)
		}
		if !reflect.DeepEqual(got.Nodes(), want.Nodes()) || !reflect.DeepEqual(got.Relations(), want.Relations()) ||
			!reflect.DeepEqual(got.DocumentDependencies(), want.DocumentDependencies()) ||
			!reflect.DeepEqual(got.DirectoryDependencies(), want.DirectoryDependencies()) {
			t.Errorf("batch size %d changed the published graph", size)
		}
	}
}
