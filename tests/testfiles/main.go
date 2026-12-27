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

// +spec=Only known top-level tests narrow a package. Shared setup, helpers
// and stale symbol hints keep all tests in the package.
// +link=component://docs/verifier/cases.md#增量测试
func testFilter(files []string, hints map[string][]string) string {
	var names []string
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
			suffix, test := strings.CutPrefix(name, "Test")
			first, _ := utf8.DecodeRuneInString(suffix)
			if !test || name == "TestMain" || unicode.IsLower(first) {
				return ""
			}
			delete(pending, name)
			names = append(names, name)
		}
		if len(pending) > 0 || before == len(names) {
			return ""
		}
	}
	return "^(" + strings.Join(names, "|") + ")$"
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
