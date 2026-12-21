package golang

import (
	"go/ast"

	canopy "m31labs.dev/canopy/pkg/facts"
)

// Signature facts own parameter ordering and grouped-name expansion; this
// projection binds their type syntax to the same AST identities as references.
func applyGoSignatures(f *Facts, signatures []canopy.SignatureFact, expressions map[Span]ast.Expr, describe func(ast.Expr) *GoType, callbacks map[Span]bool) {
	byName := map[int][]int{}
	for i, d := range f.Declarations {
		byName[d.NameSpan.Start] = append(byName[d.NameSpan.Start], i)
	}
	for _, s := range signatures {
		shape := &GoType{Kind: "function", Target: -1}
		var sites []Span
		for slot, p := range s.Parameters {
			site := Span{Start: int(p.NameStartByte), End: int(p.NameEndByte)}
			if callbacks[site] {
				if sites == nil {
					sites = make([]Span, len(s.Parameters))
				}
				sites[slot] = site
			}
			expr := expressions[Span{Start: int(p.TypeStartByte), End: int(p.TypeEndByte)}]
			var typ *GoType
			if !p.Variadic {
				switch expr.(type) {
				case *ast.Ident, *ast.SelectorExpr:
					typ = describe(expr)
				}
			}
			shape.Parameters = append(shape.Parameters, typ)
		}
		// A method expression supplies an extra receiver. Fixed arity
		// disambiguates bound methods only for non-variadic signatures.
		if sites != nil && !s.Parameters[len(s.Parameters)-1].Variadic {
			name := Span{Start: int(s.NameStartByte), End: int(s.NameEndByte)}
			f.Values.ParameterSites[name] = sites
		}
		for _, p := range s.Results {
			expr := expressions[Span{Start: int(p.TypeStartByte), End: int(p.TypeEndByte)}]
			shape.Results = append(shape.Results, describe(expr))
		}
		for _, i := range byName[int(s.NameStartByte)] {
			f.Declarations[i].Extension = shape
		}
	}
}

// +tmp=Canopy emits Go signatures only for named declarations. Remove
// this projection once FactSignatures includes function literal slots.
// +link=component://docs/languages.md#go
func recordLiteralParameters(f *Facts, expressions map[Span]ast.Expr, b goBindings, callbacks map[Span]bool) {
	for span, index := range f.Values.FunctionLiterals {
		params := expressions[span].(*ast.FuncLit).Type.Params
		if len(params.List) == 0 {
			continue
		}
		if _, variadic := params.List[len(params.List)-1].Type.(*ast.Ellipsis); variadic {
			continue
		}
		var sites []Span
		slot := 0
		for _, field := range params.List {
			for _, id := range field.Names {
				at := b.at(id)
				if callbacks[at] {
					if sites == nil {
						sites = make([]Span, params.NumFields())
					}
					sites[slot] = at
				}
				slot++
			}
		}
		if sites != nil {
			f.Values.ParameterSites[f.Declarations[index].NameSpan] = sites
		}
	}
}
