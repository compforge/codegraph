// Package tsgo supplies TypeScript checker evidence from a virtual project.
package tsgo

import (
	"context"

	"github.com/compforge/codegraph/internal/language/adapters/ecmascript/tsprogram"
	"github.com/compforge/codegraph/pkg"
)

// Environment is the JSON output of declarations.mjs --environment.
// Pass both fields to the owning Component to retain the built-in checker's
// repository property and call analysis.
// +link=component://docs/frontend/typescript.md#声明环境
type Environment struct {
	Declarations pkg.TypeScriptDeclarations `json:"declarations"`
	Project      Project                    `json:"project"`
}

// Project is the virtual dependency tree consumed by the TypeScript checker.
type Project = pkg.TypeScriptLibrary

// New freezes the supplied environment. Each invocation builds a new program
// from the admitted JS, TS and TSX sources and the SDK's embedded ES2023 library.
func New(project Project) pkg.ReceiverProvider {
	p := tsprogram.Project(project).Clone()
	return func(ctx context.Context, project pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
		return p.Receivers(ctx, project, sites, nil)
	}
}
