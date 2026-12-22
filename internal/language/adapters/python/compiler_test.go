package python

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tamnd/gopy/parser"
	"github.com/tamnd/gopy/symtable"
)

// +case=Nested blocks map to source byte offsets. If symtable rejects an
// unmatched nonlocal, the compiler AST still preserves navigable declarations.
func TestCompilerScopes(t *testing.T) {
	const source = "def outer():\n    x = 1\n    def inner():\n        nonlocal x\n        return x\n"
	f := Facts{Language: "python", Path: "code.py", Source: []byte(source), LineStarts: []int{0, 13, 23, 40, 59}}
	mod, _ := parser.ParseString(source, f.Path, parser.ModeFile)
	blocks := compileScopes(f, mod)
	outer, inner := blocks[0], blocks[strings.Index(source, "def inner")]
	if outer == nil || inner == nil || outer.GetScope("x") != symtable.Cell || inner.GetScope("x") != symtable.Free {
		t.Fatalf("incomplete closure: %v", blocks)
	}
	f.Source = []byte("def inner():\n    nonlocal x\n    return x\n")
	f.LineStarts = []int{0, 13, 28}
	mod, _ = parser.ParseString(string(f.Source), f.Path, parser.ModeFile)
	if compileScopes(f, mod) != nil {
		t.Fatal("expected rejected symbol table")
	}
	got, err := Extract(t.Context(), f, time.Second)
	if err != nil || len(got.Declarations) != 1 || got.Declarations[0].Name != "inner" {
		t.Fatal(got.Declarations, err)
	}
	if _, err = Extract(t.Context(), f, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
