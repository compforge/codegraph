package evaluation_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

// +case=Every checked-in project can be discovered and its companion
// files read before downloading any target source.
// +link=component://docs/verifier/corpus.md#添加项目
func TestProjectInputs(t *testing.T) {
	projects, err := repositories(os.DirFS("../projects"))
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range projects {
		var name string
		switch project.Language {
		case "python":
			name = "bindings.json"
		case "typescript":
			name = "profile.json"
		default:
			continue
		}
		file := project.file(name)
		data, err := os.ReadFile(file)
		if err != nil {
			t.Error(err)
		} else if !json.Valid(data) {
			t.Errorf("%s: invalid JSON", file)
		}
	}
}

func TestProjectDiscovery(t *testing.T) {
	const manifest = `repository = "https://github.com/example/demo"
commit = "0123456789012345678901234567890123456789"
archiveSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
`
	file := &fstest.MapFile{Data: []byte(manifest)}
	projects := fstest.MapFS{"go/demo/project.toml": file}
	repos, err := repositories(projects)
	if err != nil || len(repos) != 1 || repos[0].Name != "demo" || repos[0].Language != "go" {
		t.Fatalf("project discovery: %v, %v", repos, err)
	}
	for _, tc := range []struct{ path, text, reason string }{
		{"typescript/demo", manifest, "ambiguous corpus name"},
		{"go/all", manifest, "ambiguous corpus name"},
		{"go/other", strings.Replace(manifest, "0123456789", "", 1), "full commit"},
		{"python/pkg", manifest, "sourceRoot"},
		{"go/typo", manifest + "extra = true", "project.toml"},
		{"rust/lib", manifest, "unsupported corpus language"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			files := fstest.MapFS{"go/demo/project.toml": file, tc.path + "/project.toml": {Data: []byte(tc.text)}}
			if _, err := repositories(files); err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("want %q, got %v", tc.reason, err)
			}
		})
	}
}
