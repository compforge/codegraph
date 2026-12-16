package language

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/semantic"
)

// +case=The first iterable uses the class body, while comprehension and method bodies skip it. A nonlocal directive can target a later binding.
func TestPythonScopeLookup(t *testing.T) {
	const source = `value = 0
def outer():
    class C:
        value = 1
        items = [value for x in value]
        def method(self):
            return value
    def update():
        nonlocal value
        [(value := x) for x in [1]]
        return value
    def read():
        global value
        return value
    value = 2
`
	f, err := Extract(context.Background(), "scope.py", []byte(source), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ token, owner string }{
		{"value for x", "value = 2"},
		{"value]", "value = 1"},
		{"value\n    def update", "value = 2"},
		{"value :=", "value = 2"},
		{"value\n    def read", "value = 2"},
		{"value\n    value = 2", "value = 0"},
	} {
		off := strings.Index(source, tc.token)
		got := f.Lexical.Lookup("value", semantic.Span{Start: off, End: off + len("value")})
		if off < 0 || len(got) != 1 || got[0].NameSite.Start != strings.Index(source, tc.owner) {
			t.Errorf("%q: expected %q, got %+v", tc.token, tc.owner, got)
		}
	}
}

// +case=The parameter of a type predicate is a value even within a return type annotation.
func TestTypePredicateBindings(t *testing.T) {
	const source = "interface Item {}\nconst check = (item: unknown): item is Item => Boolean(item)"
	for _, path := range []string{"guard.ts", "guard.tsx"} {
		f, err := Extract(t.Context(), path, []byte(source), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]semantic.BindingSpace{
			strings.Index(source, "item is"):  semantic.ValueSpace,
			strings.LastIndex(source, "Item"): semantic.TypeSpace,
		}
		for _, r := range f.References {
			space, ok := want[r.Start]
			if !ok {
				continue
			}
			if r.Space() != space {
				t.Fatalf("%s: %+v, expected space %d", path, r, space)
			}
			delete(want, r.Start)
		}
		if len(want) != 0 {
			t.Errorf("%s: missing sites %v", path, want)
		}
	}
}
