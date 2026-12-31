package frontend

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/frontend/ecmascript"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// PrepareComponents snapshots caller-owned inputs and reports the evidence
// already charged before per-import mappings are added.
// +link=component://docs/analysis.md#仓内目标与外部依赖
func PrepareComponents(components []pkg.Component, limit int) (ir.ResolutionContext, int, error) {
	out := ir.ResolutionContext{Components: map[string]pkg.Component{}, GoModuleHints: map[string]string{}}
	used := len(components)
	for _, c := range components {
		used += len(c.Manifests) + len(c.Entrypoints)
		if used > limit {
			return out, 0, fmt.Errorf("%w: components", pkg.ErrBuildBudget)
		}
		if !fs.ValidPath(c.Root) || strings.ContainsRune(c.Root, '\\') {
			return out, 0, fmt.Errorf("invalid component root %q", c.Root)
		}
		if _, ok := out.Components[c.Root]; ok {
			return out, 0, fmt.Errorf("duplicate component root %q", c.Root)
		}
		c.Entrypoints = append([]string(nil), c.Entrypoints...)
		c.Manifests = append([]string(nil), c.Manifests...)
		for _, name := range c.Manifests {
			if !fs.ValidPath(name) || name == "." || strings.ContainsRune(name, '\\') || path.Dir(name) != c.Root {
				return out, 0, fmt.Errorf("invalid manifest %q for component %q", name, c.Root)
			}
		}
		if c.GoModule != "" {
			if strings.TrimSpace(c.GoModule) == "" {
				return out, 0, fmt.Errorf("invalid Go module for %q", c.Root)
			}
			out.GoModuleHints[c.Root] = c.GoModule
		}
		if c.TypeScriptLibrary != nil && c.TypeScriptProvider != nil {
			return out, 0, fmt.Errorf("component %q supplies both TypeScriptLibrary and TypeScriptProvider", c.Root)
		}
		var cost int
		var err error
		if c.TypeScriptLibrary != nil {
			c.TypeScriptLibrary, cost, err = ecmascript.CopyLibrary(c.TypeScriptLibrary, limit-used)
			if err != nil {
				return out, 0, fmt.Errorf("component %q: %w", c.Root, err)
			}
			used += cost
		}
		c.TypeScriptDeclarations, cost, err = ecmascript.CopyDeclarations(c.TypeScriptDeclarations, limit-used)
		if err != nil {
			return out, 0, fmt.Errorf("component %q: %w", c.Root, err)
		}
		used += cost
		out.Components[c.Root] = c
	}
	// Check ownership only after indexing all roots, including nested components.
	// +link=component://docs/analysis.md#组件入口
	for _, c := range components {
		for _, name := range c.Entrypoints {
			if !fs.ValidPath(name) || name == "." || strings.ContainsRune(name, '\\') || out.Owner(name).Root != c.Root {
				return out, 0, fmt.Errorf("invalid entrypoint %q for component %q", name, c.Root)
			}
		}
	}
	return out, used, nil
}
