package golang

import (
	"go/token"
	"go/types"
	"testing"
)

func TestLibrarySignatures(t *testing.T) {
	c := checker{fset: token.NewFileSet(), libraries: make(map[string]*types.Package)}
	imports := packageImports{checker: &c}
	for path := range librarySignatures {
		pkg, err := imports.Import(path)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := imports.Import(path); err != nil || again != pkg {
			t.Fatalf("%s lost package identity: %v", path, err)
		}
	}
}
