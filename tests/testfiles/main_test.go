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
