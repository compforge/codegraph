package python

import "github.com/compforge/codegraph/internal/compiler/ir"

// retainCapturedLocals promotes only lexical storage needed by a nested callable.
// Ordinary unsupported locals remain binding evidence; a capture needs a stable
// target so admission can retain its dependency bridge.
// +spec=Promotion preserves existing declaration indexes and lexical shadowing.
// +spec=Captured locals from the same assignment remain siblings regardless of reference order.
// +why=Newly promoted storage is not a lexical container for later promotions.
// +case=component://tests/semantics/python_capture_parent_test.go
// +link=component://docs/compiler/README.md
func (d *Dialect) retainCapturedLocals(f *Facts) {
	if f.Lexical == nil {
		return
	}
	owners := *f // Keep the original declaration slice length while promotions append to f.
	slots := map[ir.Span]int{}
	for i, b := range f.Lexical.Bindings {
		slots[b.NameSite] = i
	}
	for _, r := range f.References {
		if _, state := f.Local(r); state != ir.Shadowed || r.Receiver != "" || r.Member {
			continue
		}
		bindings := f.Lexical.Lookup(r.Name, r.Span)
		if len(bindings) != 1 {
			continue
		}
		b := bindings[0]
		if (b.Kind != "local" && b.Kind != "parameter") || b.Target >= 0 || f.Lexical.Scopes[b.Scope].Kind != "function" {
			continue
		}
		scope := f.Lexical.ScopeAt(r.Span)
		if d.scopes[scope] != nil {
			cell, ok := d.scopes.cell(f.Lexical, scope, r.Name)
			if !ok || cell != b.Scope {
				continue
			}
		} else if !crossesFunction(f.Lexical, scope, b.Scope) {
			continue
		}
		parent := ir.EnclosingDeclaration(owners, b.Span)
		if parent < 0 || parent == r.Owner {
			continue
		}
		target := len(f.Declarations)
		f.Declarations = append(f.Declarations, ir.Declaration{Name: b.Name, QualifiedName: f.Declarations[parent].QualifiedName + "." + b.Name, Kind: "variable", Parent: parent, Span: b.Span, NameSpan: b.NameSite})
		f.Lexical.Bindings[slots[b.NameSite]].Target = target
	}
}

// +why=If Gopy rejects a directive, retain independent captures whose
// lexical path still crosses a function in the recovered syntax.
func crossesFunction(t *ir.SymbolTable, scope, owner int) bool {
	crossed := false
	for scope >= 0 && scope != owner {
		if t.Scopes[scope].Kind == "function" {
			crossed = true
		}
		scope = t.Scopes[scope].Parent
	}
	return scope == owner && crossed
}
