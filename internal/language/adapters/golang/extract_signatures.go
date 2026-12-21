package golang

import "go/ast"

type functionSyntax struct {
	signature        *ast.FuncType
	literal, pointer bool
}

type methodSignature struct {
	pointer             bool
	parameters, results []string
	variadic            bool
}

func method(d Declaration) *methodSignature {
	if t := typeShape(d.Extension); t != nil {
		return t.method
	}
	return nil
}

// Keep named method types as written for contract comparison. Unknown
// composites still occupy one slot for each name, including blank names.
func (b goBindings) fieldTypes(f *Facts, fields *ast.FieldList) []string {
	if fields == nil {
		return nil
	}
	slots := make([]string, 0, fields.NumFields())
	for _, field := range fields.List {
		expr := field.Type
		if rest, ok := expr.(*ast.Ellipsis); ok {
			expr = rest.Elt
		}
		at := b.at(expr)
		for range max(1, len(field.Names)) {
			slots = append(slots, string(f.Source[at.Start:at.End]))
		}
	}
	return slots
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
			shape.method = &methodSignature{pointer: functions[d.NameSpan].pointer, parameters: b.fieldTypes(f, params), results: b.fieldTypes(f, fn.Results), variadic: variadic}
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
