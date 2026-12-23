package golang

import "go/ast"

type functionSyntax struct {
	signature        *ast.FuncType
	literal, pointer bool
}

func (b goBindings) applySignatures(f *Facts, functions map[Span]functionSyntax, describe func(ast.Expr) *GoType, callbacks map[Span]bool) {
	for i := range f.Declarations {
		d := &f.Declarations[i]
		fn := functions[d.NameSpan].signature
		if fn == nil {
			continue
		}
		shape := describe(fn)
		d.Extension = shape
		params := fn.Params
		variadic := false
		if len(params.List) > 0 {
			_, variadic = params.List[len(params.List)-1].Type.(*ast.Ellipsis)
		}
		if d.Kind == "method" {
			shape.pointerReceiver = functions[d.NameSpan].pointer
		}
		if variadic {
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
			f.Values.ParameterSites[d.NameSpan] = sites
		}
	}
}
