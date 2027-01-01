// Command testfiles runs Go tests selected by the root Makefile.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

func testName(name string) bool {
	suffix, ok := strings.CutPrefix(name, "Test")
	first, _ := utf8.DecodeRuneInString(suffix)
	return ok && name != "TestMain" && !unicode.IsLower(first)
}

// +spec=Only explicit helper hints allow tracing callers across test files.
// Shared setup and incomplete caller evidence keep the whole package.
// +link=component://docs/verifier/cases.md#增量测试
func testFilter(files []string, hints map[string][]string) string {
	var names, helpers []string
	for _, file := range files {
		if !strings.HasSuffix(file, "_test.go") || len(hints) > 0 && len(hints[file]) == 0 {
			return ""
		}
		src, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			return ""
		}
		pending := make(map[string]bool)
		for _, name := range hints[file] {
			pending[name] = true
		}
		before := len(names)
		for _, decl := range src.Decls {
			if group, ok := decl.(*ast.GenDecl); ok && group.Tok == token.IMPORT {
				continue
			}
			fn, ok := decl.(*ast.FuncDecl)
			if len(hints) > 0 && (!ok || !pending[fn.Name.Name]) {
				continue
			}
			if !ok || fn.Recv != nil {
				return ""
			}
			name := fn.Name.Name
			delete(pending, name)
			switch {
			case testName(name):
				names = append(names, name)
			case len(hints) == 0 || name == "init" || name == "TestMain":
				return ""
			default:
				helpers = append(helpers, name)
			}
		}
		if len(pending) > 0 || len(hints) == 0 && before == len(names) {
			return ""
		}
	}
	if len(helpers) > 0 {
		tests := helperTests(filepath.Dir(files[0]), helpers)
		if len(tests) == 0 {
			return ""
		}
		names = append(names, tests...)
	}
	slices.Sort(names)
	return "^(" + strings.Join(slices.Compact(names), "|") + ")$"
}

// Index references as well as calls so passing a helper as a callback
// selects the enclosing test. A reference outside a free function has no
// safe test boundary and is recorded with an empty caller.
func testCallers(dir string) map[string][]string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	callers := make(map[string][]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		for _, decl := range file.Decls {
			var caller string
			var body ast.Node = decl
			if fn, ok := decl.(*ast.FuncDecl); ok {
				if fn.Body == nil {
					continue
				}
				body = fn.Body
				if fn.Recv == nil {
					caller = fn.Name.Name
				}
			}
			ast.Inspect(body, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					callers[id.Name] = append(callers[id.Name], caller)
				}
				return true
			})
		}
	}

	return callers
}

func helperTests(dir string, helpers []string) []string {
	callers := testCallers(dir)
	var tests []string
	for _, helper := range helpers {
		// Each selected helper must reach a test, even if another hint succeeded.
		before := len(tests)
		seen := make(map[string]bool)
		pending := []string{helper}
		for len(pending) > 0 {
			name := pending[0]
			pending = pending[1:]
			if seen[name] {
				continue
			}
			seen[name] = true
			if len(callers[name]) == 0 {
				return nil
			}
			for _, caller := range callers[name] {
				switch {
				case caller == "", caller == "init", caller == "TestMain":
					return nil
				case testName(caller):
					tests = append(tests, caller)
				default:
					pending = append(pending, caller)
				}
			}
		}
		if before == len(tests) {
			return nil
		}
	}
	return tests
}

func main() {
	hints := make(map[string][]string)
	for _, item := range strings.Fields(os.Getenv("GO_TEST_SYMBOLS")) {
		file, name, _ := strings.Cut(item, ":")
		hints[file] = append(hints[file], name)
	}
	packages := make(map[string][]string)
	for _, file := range os.Args[1:] {
		dir := filepath.Dir(file)
		packages[dir] = append(packages[dir], file)
	}
	for _, dir := range slices.Sorted(maps.Keys(packages)) {
		args := []string{"test", "-race", "-count=1"}
		if filter := testFilter(packages[dir], hints); filter != "" {
			args = append(args, "-run", filter)
		}
		fmt.Printf("%s: go %s\n", dir, strings.Join(args, " "))
		cmd := exec.Command("go", args...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = dir, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "%s: go test: %v\n", dir, err)
			os.Exit(1)
		}
	}
}
