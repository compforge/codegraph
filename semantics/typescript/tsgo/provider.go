// Package tsgo supplies TypeScript checker evidence from a virtual project.
package tsgo

import (
	"context"
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/language/adapters/ecmascript/tsprogram"
	"github.com/compforge/codegraph/pkg"
)

// Environment is the JSON output of declarations.mjs --environment.
// Pass Declarations to the shared binder and Project to New for the checker.
// +link=component://docs/languages.md#声明环境
type Environment struct {
	Declarations pkg.TypeScriptDeclarations `json:"declarations"`
	Project      Project                    `json:"project"`
}

// Project describes supplemental files outside the admitted snapshot.
// Files and Roots use paths relative to /node_modules. Paths provides
// TypeScript import mappings relative to /src, the admitted source tree.
type Project struct {
	Files map[string]string   `json:"files"`
	Roots []string            `json:"roots"`
	Paths map[string][]string `json:"paths"`
}

// New freezes the supplied environment. Each invocation builds a new program
// from the admitted JS, TS and TSX sources and the SDK's embedded ES2023 library.
func New(project Project) pkg.ReceiverProvider {
	p := Project{Files: maps.Clone(project.Files), Roots: slices.Clone(project.Roots), Paths: maps.Clone(project.Paths)}
	for name, targets := range p.Paths {
		p.Paths[name] = slices.Clone(targets)
	}
	return func(ctx context.Context, project pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
		return tsprogram.Project(p).Receivers(ctx, project, sites, nil)
	}
}
