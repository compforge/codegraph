package internal_test

import (
	"os"
	"testing"

	"golang.org/x/mod/modfile"
)

// +case=Consumers inherit the library's GoGraph requirement. A replacement
// in a main module could hide a version that consumers cannot build.
// +link=component://AGENTS.md#开发约定
func TestGoGraphFork(t *testing.T) {
	const fork = "github.com/qiankunli/GoGraph"
	version := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		mod, err := modfile.Parse(path, data, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range mod.Replace {
			if r.Old.Path == fork || r.New.Path == fork {
				t.Errorf("%s must use %s without a replacement", path, fork)
			}
		}
		for _, r := range mod.Require {
			if r.Mod.Path == fork {
				return r.Mod.Version
			}
		}
		t.Fatalf("%s must require %s", path, fork)
		return ""
	}
	want := version("../go.mod")
	if got := version("../tests/verifier/go.mod"); got != want {
		t.Errorf("verifier uses %s, want %s", got, want)
	}
}
