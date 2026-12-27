package python

import (
	"github.com/tamnd/gopy/ast"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Resolve a class annotation at its definition site, outside the
// function body. Imports and actual targets belong to the current snapshot.
// +link=component://docs/frontend/python.md#模块与导入
func (d *Dialect) annotation(node ast.Expr) (ir.ValueExpr, bool) {
	at := d.span(node.Position())
	typ := ir.ValueExpr{Op: ir.NamedType, Input: at}
	switch n := node.(type) {
	case *ast.Name:
		typ.Name = n.Id
	case *ast.Attribute:
		root, ok := n.Value.(*ast.Name)
		if !ok {
			return ir.ValueExpr{}, false
		}
		typ.Name, typ.Qualifier = n.Attr, root.Id
	default:
		return ir.ValueExpr{}, false
	}
	return typ, true
}

// +spec=Only an undecorated synchronous function can directly supply
// its declared result. A generator call returns an iterator.
// +link=component://docs/frontend/python.md#模块与导入
func (d *Dialect) recordResult(fn *ast.FunctionDef, name Span) {
	block := d.blocks[fn]
	if fn.Returns == nil || len(fn.DecoratorList) != 0 || block == nil || block.Generator {
		return
	}
	typ, ok := d.annotation(fn.Returns)
	if !ok {
		return
	}
	v := valueFlow(d.f)
	if v.ResultAnnotations == nil {
		v.ResultAnnotations = make(map[Span]ir.ValueExpr)
	}
	v.ResultAnnotations[name] = typ
}

// +spec=The right-hand side belongs to this write. A later store can
// replace it without changing earlier copies. Binding identifies the
// callee before inference consults its result.
// +link=component://docs/compiler/analysis.md#局部值流
func (d *Dialect) assignment(target, value Expression) {
	if (target.Kind == "tuple" || target.Kind == "list") && (value.Kind == "tuple" || value.Kind == "list") && len(target.Children) == len(value.Children) {
		for i, t := range target.Children {
			if t.Kind == "list_splat" || value.Children[i].Kind == "list_splat" {
				return
			}
		}
		for i, t := range target.Children {
			d.assignment(t, value.Children[i])
		}
		return
	}
	if target.Kind != "identifier" {
		return
	}
	var operand ir.ValueExpr
	switch value.Kind {
	case "identifier":
		operand = ir.ValueExpr{Op: ir.ValueName, Name: value.Text}
	case "call":
		if len(value.Children) == 0 {
			return
		}
		fn := value.Children[0]
		operand = ir.ValueExpr{Op: ir.CallResult, Name: fn.Text, Input: fn.Span}
		switch fn.Kind {
		case "identifier":
		case "attribute":
			if len(fn.Children) != 1 || fn.Children[0].Kind != "identifier" {
				return
			}
			operand.Qualifier = fn.Children[0].Text
		default:
			return
		}
	default:
		return
	}
	valueFlow(d.f).RecordWrite(target.Span, value.Span, operand)
}

func valueFlow(f *Facts) *ir.ValueFlow {
	if f.Values == nil {
		f.Values = &ir.ValueFlow{Values: map[Span]ir.ValueExpr{}}
	}
	return f.Values
}

// +spec=A single local named assignment may supply a callable candidate. A generator binds the name without proving that its body has run.
// +link=component://docs/compiler/README.md
func (d *Dialect) bindNamedValues(f *Facts) {
	if len(d.namedValues) == 0 {
		return
	}
	// +why=A nonlocal write can precede the comprehension in source.
	// Resolve the cell after lexical redirects, before granting any alias.
	// +case=component://tests/semantics/python_sdk_flow_test.go
	for _, ref := range f.References {
		if ref.Member || ref.Receiver != "" || (ref.Kind != pkg.Writes && ref.Kind != ir.ReadWriteUse) {
			continue
		}
		if slot, ok := f.Lexical.FlowVariable(ref.Name, ref.Span); ok {
			delete(d.namedValues, d.stored[slot])
		}
	}
	for _, call := range f.Calls {
		if call.Blocked || call.Imported || call.Receiver != "" {
			continue
		}
		bindings := f.Lexical.Lookup(call.Name, call.NameSpan)
		if len(bindings) != 1 {
			continue
		}
		b := bindings[0]
		rhs, ok := d.namedValues[b.NameSite]
		if !ok || b.End > call.Start || f.Lexical.Scopes[b.Scope].Kind != "function" {
			continue
		}
		scope := f.Lexical.ScopeAt(b.NameSite)
		for f.Lexical.Scopes[scope].Kind == "comprehension" {
			scope = f.Lexical.Scopes[scope].Parent
		}
		if scope != b.Scope {
			continue
		}
		values := valueFlow(f).Values
		values[rhs] = ir.ValueExpr{Op: ir.ValueName, Name: string(f.Source[rhs.Start:rhs.End])}
		values[b.NameSite] = ir.ValueExpr{Op: ir.AliasValue, Input: rhs}
		values[call.NameSpan] = ir.ValueExpr{Op: ir.ValueName, Name: call.Name}
	}
}
