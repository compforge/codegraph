package python

import (
	"github.com/tamnd/gopy/ast"
	"github.com/tamnd/gopy/future"
	"github.com/tamnd/gopy/symtable"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// Gopy keys blocks by AST node identity. Keep that mapping private to
// extraction and transfer entries to the corresponding IR scope indexes.
type compilerScopes map[int]*symtable.Entry

func compileScopes(f Facts, mod ast.Mod) map[any]*symtable.Entry {
	ff, err := future.FromAST(mod, f.Path)
	if err != nil {
		return nil
	}
	table, err := symtable.Build(mod, f.Path, ff)
	if err != nil {
		return nil
	}
	return table.Blocks
}

// +spec=A function-local store shadows an outer import throughout the block,
// even if no source declaration can be emitted for the local name.
// +link=component://docs/compiler/README.md#局部编译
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
			case symtable.Free:
				if cell, ok := scopes.cell(t, i, name); ok {
					t.Redirect(i, name, cell)
				}
			case symtable.Local, symtable.Cell:
				// Gopy inlines non-generator comprehensions into their parent.
				// The iteration target is still private to the original block.
				if block.Symbols[name]&(symtable.DefLocal|symtable.DefCompIter) == symtable.DefLocal && len(t.Declared(i, name, ir.ValueSpace)) == 0 {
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
