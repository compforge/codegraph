package cases_test

import (
	"flag"
	"io/fs"
	"os"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

var (
	language  = flag.String("language", "", "select one language directory")
	selection = flag.String("case", "", "select a case or directory under testdata")
)

func TestCases(t *testing.T) {
	root := os.DirFS("testdata")
	cases, err := fs.Glob(root, "*/*/*")
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.TrimSuffix(*selection, "/")
	matched := 0
	for _, id := range cases {
		if *language != "" && !strings.HasPrefix(id, *language+"/") {
			continue
		}
		if prefix != "" && id != prefix && !strings.HasPrefix(id, prefix+"/") {
			continue
		}
		matched++
		t.Run(id, func(t *testing.T) {
			dir, err := fs.Sub(root, id)
			if err != nil {
				t.Fatal(err)
			}
			spec, docs, err := loadCase(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Log(spec.Description)
			g, report, err := cg.Build(t.Context(), id, docs, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			checkCase(t, spec, docs, g, report)
		})
	}
	if matched == 0 {
		t.Fatalf("no matching cases for language=%q case=%q", *language, *selection)
	}
}
