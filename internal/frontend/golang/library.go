package golang

import (
	"go/ast"
	"go/parser"
	"go/types"
)

// +spec=Model the container contracts at the SDK boundary. go/types owns
// instantiation, aliases and range semantics. No library declarations enter IR.
// +link=component://docs/frontend/go.md#标准库签名
var librarySignatures = map[string]string{
	"iter": `package iter
type Seq[V any] func(yield func(V) bool)`,
	"maps": `package maps
import "iter"
func Clone[M ~map[K]V, K comparable, V any](m M) M {}
func Values[M ~map[K]V, K comparable, V any](m M) iter.Seq[V] {}
func Keys[M ~map[K]V, K comparable, V any](m M) iter.Seq[K] {}`,
	"slices": `package slices
import "iter"
func Clone[S ~[]E, E any](s S) S {}
func Chunk[S ~[]E, E any](s S, n int) iter.Seq[S] {}
func Collect[E any](seq iter.Seq[E]) []E {}`,
}

func (c *packageLoader) library(path, src string) (*types.Package, error) {
	if pkg := c.libraries[path]; pkg != nil {
		return pkg, nil
	}
	// Share the checker's position space so SDK identities never alias
	// declarations in the snapshot. Model imports stay inside the catalog.
	file, err := parser.ParseFile(c.fset, "<"+path+">", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	cfg := types.Config{Importer: packageImports{loader: c}, IgnoreFuncBodies: true}
	pkg, err := cfg.Check(path, c.fset, []*ast.File{file}, nil)
	if err != nil {
		return nil, err
	}
	c.libraries[path] = pkg
	return pkg, nil
}
