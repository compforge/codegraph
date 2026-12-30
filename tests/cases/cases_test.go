package cases

import (
	"flag"
	"os"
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
	selected, err := Select(root, *language, *selection)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range selected {
		t.Run(spec.ID, func(t *testing.T) {
			docs, err := spec.LoadDocuments(root)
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
			g, report, err := cg.Analyze(ctx, spec.ID, docs, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			checkCase(t, spec, docs, g, report)
			checkCallGoals(ctx, t, spec, docs, g)
		})
	}
}
