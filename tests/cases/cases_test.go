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
	tracePasses = flag.Bool("trace-passes", false, "print pass times and work deltas")
	dumpAfter   = flag.String("dump-after", "", "print IR after this compiler phase")
	dumpPath    = flag.String("dump-path", "", "restrict IR output to one source path")
	language    = flag.String("language", "", "select one language directory")
	selection   = flag.String("case", "", "select a case or directory under testdata")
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
			debug := cg.CompilerDebug{VerifyPhases: true}
			if *tracePasses {
				debug.Trace = t.Output()
			}
			if *dumpAfter != "" {
				debug.Dump = t.Output()
				debug.DumpAfter = *dumpAfter
				debug.Path = *dumpPath
			}
			ctx := cg.WithCompilerDebug(t.Context(), debug)
			g, report, err := cg.Build(ctx, id, docs, cg.Options{})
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
