package golang

import "go/ast"

func goEntrypoint(pkg string, fn *ast.FuncDecl) bool {
	return fn.Recv == nil && fn.Type.TypeParams.NumFields() == 0 && fn.Type.Params.NumFields() == 0 && fn.Type.Results.NumFields() == 0 &&
		(fn.Name.Name == "init" || fn.Name.Name == "main" && pkg == "main")
}
