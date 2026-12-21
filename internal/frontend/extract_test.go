package frontend

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// +case:id=parse_context_budget,desc=`Caller cancellation and document parse budget`,expect=`Context error without accepting parsed facts`
func TestExtractContextAndBudget(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	for _, tt := range []struct {
		name    string
		ctx     context.Context
		timeout time.Duration
		want    error
	}{
		{"cancelled", cancelled, time.Second, context.Canceled},
		{"parent deadline", expired, time.Second, context.DeadlineExceeded},
		{"parse budget", context.Background(), time.Nanosecond, context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for name, source := range map[string]string{"main.go": "package main\nfunc main() {}\n", "app.tsx": "export * from './api'"} {
				_, err := Extract(tt.ctx, name, []byte(source), tt.timeout)
				if !errors.Is(err, tt.want) {
					t.Fatalf("Extract(%s) error = %v, want %v", name, err, tt.want)
				}
			}
		})
	}
}

func TestExtractStrictParseRoutes(t *testing.T) {
	for _, tt := range []struct {
		path   string
		source string
	}{
		{"main.go", "package main\nfunc main() {}\n"},
		{"app.py", "def work():\n    pass\n"}, {"app.ts", "export const work = () => 1"}, {"types.go", "package p; type T struct { X int }"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			facts, err := Extract(context.Background(), tt.path, []byte(tt.source), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if facts.Language == "" || facts.Path != tt.path {
				t.Fatalf("missing document facts: language=%q path=%q", facts.Language, facts.Path)
			}
		})
	}
	_, err := Extract(context.Background(), "broken.go", []byte("package main\nfunc broken( {"), time.Second)
	if err == nil || !strings.Contains(err.Error(), "incomplete syntax tree") {
		t.Fatalf("Extract() error = %v, want incomplete syntax tree", err)
	}
}

// +case=Only declarations of the same SDK symbol form an interface group.
// +link=component://docs/languages.md#模块绑定
func TestTypeScriptInterfaceSymbols(t *testing.T) {
	const src = `interface Item { a: string }
namespace Local { export interface Item { b: number } }
interface Item { c: boolean }`
	f, err := Extract(t.Context(), "types.ts", []byte(src), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.DeclarationGroups) != 1 || len(f.DeclarationGroups[0]) != 2 {
		t.Fatalf("groups: %v", f.DeclarationGroups)
	}
	for i, at := range []int{strings.Index(src, "Item"), strings.LastIndex(src, "Item")} {
		if d := f.Declarations[f.DeclarationGroups[0][i]]; d.NameSpan.Start != at {
			t.Errorf("unexpected interface %s at %d, want %d", d.Name, d.NameSpan.Start, at)
		}
	}
}
