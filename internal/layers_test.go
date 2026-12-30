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

// +case=The root package delegates analysis to the engine, which selects adapters through the frontend.
// Scheduling consumes path evidence and public diagnostics independently of the frontend and compiler.
// IR can be consumed without the compiler or an adapter. Shared
// analyses can be run directly on IR, independently of pipeline order.
// Graph generation consumes recorded facts without consulting adapters.
// +spec=The analysis pipeline finishes all dependency proofs before the backend runs.
// +link=component://AGENTS.md#模型与职责
func TestSemanticLayers(t *testing.T) {
	for _, dir := range []string{"engine", "scheduler", "frontend", "ir", "extension", "compiler", "backend", "community", "graph"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && strings.HasSuffix(path, ".go") {
				checkImports(t, path, filepath.ToSlash(filepath.Dir(path)))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob("../*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		checkImports(t, path, ".")
	}
}

func checkImports(t *testing.T, path, from string) {
	t.Helper()
	if strings.HasSuffix(path, "_test.go") {
		return
	}
	const root = "github.com/compforge/codegraph/internal/"
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range f.Imports {
		name, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		if from != "." && name == "github.com/compforge/codegraph" {
			t.Errorf("%s imports the public SDK", path)
		}
		layer, _, _ := strings.Cut(from, "/")
		if layer != "frontend" && languageSDK(name) {
			t.Errorf("%s imports language SDK %s outside the frontend", path, name)
		}
		if dep, ok := strings.CutPrefix(name, root); ok && !permittedImport(from, dep) {
			t.Errorf("%s imports %s across the semantic layer boundary", path, dep)
		}
	}
}

func languageSDK(name string) bool {
	return strings.HasPrefix(name, "go/") ||
		strings.HasPrefix(name, "github.com/buke/typescript-go-internal/") ||
		name == "github.com/tamnd/gopy" || strings.HasPrefix(name, "github.com/tamnd/gopy/")
}

func permittedImport(from, dep string) bool {
	if from == "." {
		return dep == "engine" || dep == "backend/graph" || dep == "community"
	}
	if from == "backend/graph" {
		return dep == "backend/emission" || dep == "backend/identity" || dep == "graphstore"
	}
	if from == "community" {
		return dep == "graph/gonum"
	}
	if from == "graph/gonum" {
		return false
	}
	if from == "scheduler" {
		return dep == from
	}
	if dep == "ir" || from == dep {
		return true
	}
	if dep == "extension" {
		return from == "frontend" || strings.HasPrefix(from, "frontend/") || from == "compiler/pipeline" || from == "compiler/analysis/inference"
	}
	analysis := strings.HasPrefix(dep, "compiler/analysis/")
	switch from {
	case "engine":
		return dep == "scheduler" || dep == "frontend" || dep == "compiler/pipeline" || strings.HasPrefix(dep, "backend/") || dep == "graphstore"
	case "frontend":
		return strings.HasPrefix(dep, "frontend/")
	case "frontend/golang", "frontend/python", "frontend/ecmascript", "frontend/project":
		if from == "frontend/ecmascript" && (dep == "frontend/ecmascript/tsprogram" || dep == "frontend/project") {
			return true
		}
		return dep == "frontend/adapters" || dep == "frontend/syntax" || analysis
	case "compiler/pipeline":
		return analysis
	case "backend/emission":
		return dep == "backend/selection" || dep == "backend/identity"
	}
	return strings.HasPrefix(from, "compiler/analysis/") && analysis
}
