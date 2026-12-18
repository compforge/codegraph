package internal_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// +case=IR can be consumed without the compiler or an adapter. Shared
// analyses can be run directly on IR, independently of pipeline order.
// Graph generation consumes recorded facts without consulting adapters.
// +spec=Only the pipeline schedules lowering. Selection and emission cannot feed back into analysis.
// +link=component://docs/compiler.md#模型与职责
func TestSemanticLayers(t *testing.T) {
	const root = "github.com/compforge/codegraph/internal/"
	for _, dir := range []string{"ir", "analysis", "pass", "language", "frontend", "backend"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range f.Imports {
				name, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					return err
				}
				dependency, internal := strings.CutPrefix(name, root)
				if !internal {
					continue
				}
				if !permittedImport(filepath.ToSlash(filepath.Dir(path)), dependency) {
					t.Errorf("%s imports %s across the semantic layer boundary", path, dependency)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func permittedImport(from, dependency string) bool {
	if dependency == "ir" || from == dependency {
		return true
	}
	layer, _, _ := strings.Cut(from, "/")
	target, _, _ := strings.Cut(dependency, "/")
	switch layer {
	case "frontend":
		return from == "frontend" && (target == "language" || dependency == "frontend/syntax")
	case "language":
		return target == "language" || target == "analysis" || dependency == "frontend/syntax" || dependency == "pass"
	case "analysis":
		return target == "analysis"
	case "pass":
		return from == "pass/pipeline" && (target == "analysis" || dependency == "pass" || dependency == "language/adapters" || dependency == "backend/lowering")
	case "backend":
		return from == "backend/emission" && dependency == "backend/selection"
	}
	return false
}
