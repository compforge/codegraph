package internal_test

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

// +case=Go ignores replacements in dependencies. The verifier and the
// installation examples must select the same fork as the library.
// +link=component://AGENTS.md#开发约定
func TestGoGraphFork(t *testing.T) {
	const upstream = "github.com/FlavioCFOliveira/GoGraph"
	const fork = "github.com/qiankunli/GoGraph"
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	pin := func(path string) string {
		t.Helper()
		mod, err := modfile.Parse(path, read(path), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range mod.Replace {
			if r.Old.Path == upstream && r.Old.Version == "" && r.New.Path == fork && r.New.Version != "" {
				return r.New.Version
			}
		}
		t.Fatalf("%s must replace %s with a pinned %s version", path, upstream, fork)
		return ""
	}
	want := pin("../go.mod")
	if got := pin("../tests/verifier/go.mod"); got != want {
		t.Errorf("verifier uses %s, want %s", got, want)
	}
	command := "go mod edit -replace=" + upstream + "=" + fork + "@" + want
	for _, path := range []string{"../README.md", "../README.zh-CN.md"} {
		if !strings.Contains(string(read(path)), command) {
			t.Errorf("%s must install the same GoGraph fork with %q", path, command)
		}
	}
}
