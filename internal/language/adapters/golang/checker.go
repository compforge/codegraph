package golang

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// Only detached source identities leave this build. The extraction cache
// never owns the FileSet or a package checked against another snapshot.
type selectorChecker struct {
	ctx      context.Context
	index    *ir.Index
	fset     *token.FileSet
	files    map[string]*ast.File
	decls    map[token.Pos]Ref
	packages map[packageView]*types.Package
	selected map[ir.SourceLocation]ir.MethodTarget
}

type packageView struct {
	root  Ref
	tests bool
}

func newSelectorChecker(ctx context.Context, index *ir.Index) *selectorChecker {
	return &selectorChecker{
		ctx:      ctx,
		index:    index,
		fset:     token.NewFileSet(),
		files:    map[string]*ast.File{},
		decls:    map[token.Pos]Ref{},
		packages: map[packageView]*types.Package{},
		selected: map[ir.SourceLocation]ir.MethodTarget{},
	}
}

// +spec=Charge the query before checking the package and the accepted
// candidate before publication, including when the package is cached.
// +link=component://docs/compiler.md#go-成员选择
func (c *selectorChecker) project(g *ir.Graph, at ir.SourceLocation) (bool, error) {
	if err := g.Values.Charge(1); err != nil {
		return false, err
	}
	c.check(packageView{root: c.index.Roots[at.Path], tests: strings.HasSuffix(at.Path, "_test.go")})
	if err := c.ctx.Err(); err != nil {
		return false, err
	}
	target, ok := c.selected[at]
	if !ok {
		return false, nil
	}
	if err := g.Values.Charge(1); err != nil {
		return false, err
	}
	g.Selections[at] = ir.Selection{Known: true, Members: []ir.MethodTarget{target}}
	return true, nil
}

// +spec=An import must resolve to one admitted production package. Neither
// the host toolchain nor a test-only declaration supplies missing source.
// +link=component://docs/languages.md#go
type packageImports struct {
	checker *selectorChecker
	roots   map[string]Ref
}

func (i packageImports) Import(path string) (*types.Package, error) {
	if root, ok := i.roots[path]; ok {
		if pkg := i.checker.check(packageView{root: root}); pkg != nil {
			return pkg, nil
		}
	}
	return nil, fmt.Errorf("package %q unavailable in snapshot", path)
}

func (c *selectorChecker) parse(f Facts) *ast.File {
	if file := c.files[f.Path]; file != nil {
		return file
	}
	file, err := parser.ParseFile(c.fset, f.Path, f.Source, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	c.files[f.Path] = file
	src := c.fset.File(file.Pos())
	for i, d := range f.Declarations {
		if d.NameSpan.End > d.NameSpan.Start {
			pos := src.Pos(d.NameSpan.Start)
			// Grouped fields can share one nested type expression. A byte
			// position alone cannot distinguish the two enclosing fields.
			if _, exists := c.decls[pos]; exists {
				c.decls[pos] = Ref{}
			} else {
				c.decls[pos] = ir.DeclarationRef(f.Path, i)
			}
		}
	}
	return file
}

func (c *selectorChecker) check(view packageView) *types.Package {
	if pkg, seen := c.packages[view]; seen {
		return pkg
	}
	// Recursive imports see an unavailable package, never a half-built scope.
	c.packages[view] = nil
	var files []*ast.File
	imports := packageImports{checker: c, roots: map[string]Ref{}}
	for _, entry := range c.index.Namespace(view.root).Contributions() {
		if c.ctx.Err() != nil {
			return nil
		}
		if !view.tests && strings.HasSuffix(entry.Path, "_test.go") {
			continue
		}
		f := c.index.Files[entry.Path]
		file := c.parse(f)
		if file == nil {
			return nil
		}
		files = append(files, file)
		for i, imp := range f.Imports {
			targets := c.index.ImportTargets(ir.ImportItemRef(f.Path, i, -1))
			if len(targets) == 1 && c.index.Entities[targets[0]].Kind == "Package" {
				imports.roots[imp.Path] = targets[0]
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	info := types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	// +why=Recovery can pick the first of two conflicting declarations.
	// Keep the snapshot binder's candidates in that case. An unrelated
	// missing import need not discard a successfully checked local selection.
	conflict := false
	cfg := types.Config{Importer: imports, Error: func(err error) {
		if e, ok := err.(types.Error); ok && !e.Soft {
			if _, decl := c.decls[e.Pos]; decl {
				conflict = true
			}
		}
	}}
	pkg, _ := cfg.Check(c.index.Entities[view.root].QualifiedName, c.fset, files, &info)
	if conflict || c.ctx.Err() != nil {
		return nil
	}
	for expr, selection := range info.Selections {
		if c.ctx.Err() != nil {
			return nil
		}
		obj := selection.Obj()
		ref := c.decls[obj.Pos()]
		if !ref.IsDeclaration() {
			continue
		}
		d := c.index.Files[ref.Path].Declarations[ref.Declaration]
		if d.Name != expr.Sel.Name || d.Kind != "method" && d.Kind != "field" {
			continue
		}
		pos := c.fset.PositionFor(expr.Sel.Pos(), false)
		if strings.HasSuffix(pos.Filename, "_test.go") != view.tests {
			continue
		}
		at := ir.SourceLocation{Path: pos.Filename, Span: Span{Start: pos.Offset, End: pos.Offset + len(expr.Sel.Name)}}
		c.selected[at] = ir.MethodTarget{BindingTarget: bindingTarget{Ref: ref, Confidence: ir.Constrained}, Inherited: promoted(selection)}
	}
	c.packages[view] = pkg
	return pkg
}

// Interface method sets are flattened, so their index alone does not
// identify a method contributed by an embedded interface.
func promoted(s *types.Selection) bool {
	if len(s.Index()) > 1 {
		return true
	}
	if fn, ok := s.Obj().(*types.Func); ok && types.IsInterface(s.Recv()) {
		recv := fn.Signature().Recv()
		return recv != nil && !types.Identical(recv.Type(), s.Recv())
	}
	return false
}
