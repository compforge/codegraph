package golang

import (
	"go/token"
	"testing"
)

func TestLibrarySignatures(t *testing.T) {
	c := checker{fset: token.NewFileSet()}
	imports := packageImports{loader: c.loader()}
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
