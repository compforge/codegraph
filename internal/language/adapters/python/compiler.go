package python

import (
	"github.com/tamnd/gopy/ast"
	"github.com/tamnd/gopy/future"
	"github.com/tamnd/gopy/parser"
	"github.com/tamnd/gopy/symtable"

	"github.com/compforge/codegraph/internal/ir"
)

// Entries are private to extraction. Match the opening token rather than the
// body range: decorators, annotations and default arguments have other scopes.
type compilerScopes map[int]*symtable.Entry

func compileScopes(f Facts) compilerScopes {
	mod, err := parser.ParseString(string(f.Source), f.Path, parser.ModeFile)
	if err != nil {
		return nil
	}
	ff, err := future.FromAST(mod, f.Path)
	if err != nil {
		return nil
	}
	table, err := symtable.Build(mod, f.Path, ff)
	if err != nil {
		return nil
	}
	blocks := compilerScopes{}
	for node, entry := range table.Blocks {
		var pos ast.Pos
		switch n := node.(type) {
		case *ast.FunctionDef:
			pos = n.Pos
		case *ast.AsyncFunctionDef:
			pos = n.Pos
		case *ast.Lambda:
			pos = n.Pos
		default:
			continue
		}
		if pos.Lineno > 0 && pos.Lineno <= len(f.LineStarts) && pos.ColOffset >= 0 {
			blocks[f.LineStarts[pos.Lineno-1]+pos.ColOffset] = entry
		}
	}
	return blocks
}

// +spec=A function-local store shadows an outer import throughout the block,
// even if no source declaration can be emitted for the local name.
// +link=component://docs/compiler.md#局部编译
// +case=component://tests/semantics/scope_analysis_test.go
func (scopes compilerScopes) apply(t *ir.SymbolTable) {
	for i := range t.Scopes {
		block := scopes[i]
		if block == nil {
			continue
		}
		for name := range block.Symbols {
			switch block.GetScope(name) {
			case symtable.GlobalExplicit:
				t.Redirect(i, name, 0)
			case symtable.Local, symtable.Cell:
				if block.Symbols[name]&symtable.DefLocal != 0 && len(t.Declared(i, name, ir.ValueSpace)) == 0 {
					t.Redirect(i, name, -1)
				}
			}
		}
	}
}

func (scopes compilerScopes) cell(t *ir.SymbolTable, scope int, name string) (int, bool) {
	if block := scopes[scope]; block == nil || block.GetScope(name) != symtable.Free {
		return 0, false
	}
	for i := t.Scopes[scope].Parent; i > 0; i = t.Scopes[i].Parent {
		if block := scopes[i]; block != nil && block.GetScope(name) == symtable.Cell {
			return i, true
		}
	}
	return 0, false
}
