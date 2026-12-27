package golang

import (
	"go/ast"
	"go/token"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func (b goBindings) declareSpecs(f *Facts, group *ast.GenDecl, params map[*ast.Object]*ir.TypeParameter, functions map[Span]functionSyntax) {
	for _, spec := range group.Specs {
		at := b.at(spec)
		header := at
		if !group.Lparen.IsValid() {
			header.Start = b.at(group).Start
		}
		switch spec := spec.(type) {
		case *ast.TypeSpec:
			name := b.at(spec.Name)
			if spec.TypeParams != nil {
				owner := ir.SourceLocation{Path: f.Path, Span: name}
				slot := 0
				for _, field := range spec.TypeParams.List {
					for _, id := range field.Names {
						if id.Obj != nil {
							params[id.Obj] = &ir.TypeParameter{Owner: owner, Slot: slot}
						}
						slot++
					}
				}
			}
			kind := "type"
			switch t := spec.Type.(type) {
			case *ast.StructType:
				kind = "struct"
				header.End = b.at(t).Start + len("struct")
			case *ast.InterfaceType:
				kind = "interface"
				header.End = b.at(t).Start + len("interface")
			}
			if spec.Assign.IsValid() {
				kind = "type_alias"
			}
			b.declare(f, Declaration{Name: spec.Name.Name, NameSpan: name, Kind: kind, Span: at, SignatureSpan: header}, declarationDoc(spec.Doc, group.Doc, len(group.Specs)))
			b.members(f, spec.Type, spec.Name.Name, at, functions)
		case *ast.ValueSpec:
			kind := "variable"
			if group.Tok == token.CONST {
				kind = "constant"
			}
			header.End = b.at(spec.Names[len(spec.Names)-1]).End
			if spec.Type != nil {
				header.End = b.at(spec.Type).End
			}
			for _, id := range spec.Names {
				if id.Name == "_" {
					continue
				}
				// Names share one signature but each starts its own declaration.
				name := b.at(id)
				at.Start = name.Start
				b.declare(f, Declaration{Name: id.Name, NameSpan: name, Kind: kind, Span: at, SignatureSpan: header}, declarationDoc(spec.Doc, group.Doc, len(group.Specs)))
				b.members(f, spec.Type, id.Name, at, functions)
			}
		}
	}
}

func (b goBindings) members(f *Facts, expr ast.Expr, owner string, container Span, functions map[Span]functionSyntax) {
	var fields *ast.FieldList
	kind := "field"
	switch t := expr.(type) {
	case *ast.StructType:
		fields = t.Fields
	case *ast.InterfaceType:
		fields = t.Methods
		kind = "method"
	case *ast.StarExpr:
		b.members(f, t.X, owner, container, functions)
		return
	case *ast.ArrayType:
		b.members(f, t.Elt, owner, container, functions)
		return
	case *ast.MapType:
		b.members(f, t.Value, owner, container, functions)
		return
	case *ast.ParenExpr:
		b.members(f, t.X, owner, container, functions)
		return
	default:
		return
	}
	for _, field := range fields.List {
		names := field.Names
		if len(names) == 0 && kind == "field" {
			if id := operandName(field.Type); id != nil {
				names = []*ast.Ident{id}
			}
		}
		for _, id := range names {
			at := b.at(field)
			name := b.at(id)
			header := at
			if len(field.Names) > 0 {
				at.Start = name.Start
			}
			b.declare(f, Declaration{Name: id.Name, NameSpan: name, Kind: kind, Span: at, SignatureSpan: header, Container: owner, ContainerSpan: container}, field.Doc)
			if fn, ok := field.Type.(*ast.FuncType); ok && kind == "method" {
				functions[name] = functionSyntax{signature: fn}
			}
			b.members(f, field.Type, owner+"."+id.Name, at, functions)
		}
	}
}

// A qualified embedding names its base type, independent of type arguments.
func operandName(expr ast.Expr) *ast.Ident {
	switch t := ast.Unparen(expr).(type) {
	case *ast.StarExpr:
		return operandName(t.X)
	case *ast.IndexExpr:
		return operandName(t.X)
	case *ast.IndexListExpr:
		return operandName(t.X)
	case *ast.SelectorExpr:
		return t.Sel
	case *ast.Ident:
		return t
	}
	return nil
}

func extractGoTypeRelations(f *Facts, file *ast.File, fset *token.FileSet) {
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok || spec.Assign.IsValid() {
			return true
		}
		typ, ok := spec.Type.(*ast.InterfaceType)
		if !ok {
			return true
		}
		owner := -1
		for i, d := range f.Declarations {
			if d.Start == fset.Position(spec.Pos()).Offset {
				owner = i
				break
			}
		}
		if owner < 0 {
			return true
		}
		for _, field := range typ.Methods.List {
			if len(field.Names) > 0 {
				continue
			}
			span := Span{Start: fset.Position(field.Pos()).Offset, End: fset.Position(field.End()).Offset}
			name, module := goTypeHint(field.Type)
			id := operandName(field.Type)
			if name == "" || id == nil {
				f.Issues = append(f.Issues, Issue{Code: "unsupported_type_relation", Message: "interface type terms are not base-interface bindings", Subject: "relations", Relation: "extends", Span: span})
				continue
			}
			f.TypeRelations = append(f.TypeRelations, TypeRelation{Operand: (goBindings{fset: fset}).at(id), Owner: owner, Name: name, Module: module, Kind: "extends", Basis: "interface_embedding", Span: span})
		}
		return true
	})
}
