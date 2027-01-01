package main

import (
	"os"
	"path/filepath"
	"testing"
)

// +case=Compile the entire package, restricting execution only when every
// selected file points to known tests.
// +link=component://docs/verifier/cases.md#增量测试
func TestSelectedTests(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte("package example\n"+src), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	tests := write("feature_test.go", "func TestOne() {}\nfunc TestTwo() {}")
	shared := write("shared_test.go", "func helper() {}\nfunc TestMain() {}")
	for _, tc := range []struct {
		name  string
		files []string
		hints map[string][]string
		want  string
	}{
		{"file", []string{tests}, nil, "^(TestOne|TestTwo)$"},
		{"symbol", []string{tests}, map[string][]string{tests: {"TestTwo"}}, "^(TestTwo)$"},
		{"stale", []string{tests}, map[string][]string{tests: {"TestOne", "TestGone"}}, ""},
		{"shared", []string{tests, shared}, nil, ""},
		{"setup", []string{shared}, map[string][]string{shared: {"TestMain"}}, ""},
		{"missing hints", []string{tests, shared}, map[string][]string{tests: {"TestOne"}}, ""},
		{"source", []string{"feature.go"}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := testFilter(tc.files, tc.hints); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// +case=Follow named helpers through sibling files, callbacks and recursive calls.
// Include direct hints once and keep the whole package for ambiguous roots.
// +link=component://docs/verifier/cases.md#增量测试
func TestHelperSelection(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("package example\n"+src), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	helpers := write("helpers_test.go", `
func query() {}
func wrap() { query() }
func recursive() { query(); recursive() }
func unreachable() { unreachable() }
func unused() {}
func setup() {}
func initialize() {}
func shared() {}
func methodUse() {}
func testLocal() {}
func TestLocal() { query() }
`)
	write("other_test.go", `
func TestCallback() { invoke(query) }
func TestIndirect() { wrap() }
func TestRecursive() { recursive() }
func TestUnrelated() { testLocal() }
func TestMain() { setup() }
func init() { initialize() }
var fixture = shared
type suite struct{}
func (suite) run() { methodUse() }
`)
	for _, tc := range []struct {
		name  string
		hints []string
		want  string
	}{
		{"callers", []string{"query"}, "^(TestCallback|TestIndirect|TestLocal|TestRecursive)$"},
		{"overlap", []string{"TestLocal", "query", "wrap"}, "^(TestCallback|TestIndirect|TestLocal|TestRecursive)$"},
		{"direct", []string{"TestLocal"}, "^(TestLocal)$"},
		{"unused", []string{"unused"}, ""},
		{"cycle without a test", []string{"query", "unreachable"}, ""},
		{"test main", []string{"query", "setup"}, ""},
		{"init", []string{"initialize"}, ""},
		{"shared data", []string{"shared"}, ""},
		{"method", []string{"methodUse"}, ""},
		{"unknown", []string{""}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := testFilter([]string{helpers}, map[string][]string{helpers: tc.hints}); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	write("broken_test.go", "func broken(")
	if got := testFilter([]string{helpers}, map[string][]string{helpers: {"query"}}); got != "" {
		t.Fatalf("invalid sibling narrowed to %q", got)
	}
	if got := testFilter([]string{helpers}, map[string][]string{helpers: {"TestLocal"}}); got != "^(TestLocal)$" {
		t.Fatalf("direct test unexpectedly depended on siblings: %q", got)
	}
}
