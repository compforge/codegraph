package golang

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

func methodsFor(g *analysis.SemanticGraph) *methodIndex {
	return &methodIndex{namespaces: &NamespaceIndex{Index: g.Index}, shared: g.Hierarchy, types: g.Types, addressable: map[*GoType]*GoType{}}
}

func contracts(ctx context.Context, g *analysis.SemanticGraph, paths []string, limit int) error {
	edges, err := resolveImplementations(ctx, g.Index, paths, limit)
	return g.RecordRelations(edges, nil, err)
}

func references(ctx context.Context, g *analysis.SemanticGraph, paths []string, limit int) error {
	return resolveReferences(ctx, g, g.Scope.Files, paths, methodsFor(g), limit)
}

func calls(ctx context.Context, g *analysis.SemanticGraph, names []string, limit int) error {
	files := g.Scope.Files
	methods := methodsFor(g)
	namespaces := methods.namespaces
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := files[name]
		imports := namespaces.importedFiles(f)
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !call.Blocked && call.Receiver != "" && len(imports[call.Receiver]) == 0 {
				hints := usage(call.Extension)
				hints.Methods = []methodSelector{{name: call.Name, receivers: []*GoType{{Name: call.Receiver}}}}
				call.Extension = hints
			}
			supplement, err := resolveCallTargets(ctx, f, call, files, methods, g.Remaining(limit))
			if err != nil {
				return err
			}
			if len(supplement) > 0 {
				if err := g.BindCall(site, limit, supplement...); err != nil {
					return err
				}
				continue
			}
			if call.Blocked {
				site.Gap = "dynamic_call"
				continue
			}
			basis := "imported_function"
			if call.Receiver == "" {
				basis = "package_function"
			}
			candidates := functionTargets(f, site, call, imports, namespaces)
			if len(candidates) == 0 {
				if !call.Builtin {
					site.Gap = "unresolved_call"
				}
				continue
			}
			confidence := analysis.Exact
			if len(candidates) > 1 {
				confidence = analysis.Constrained
			}
			for _, target := range candidates {
				if err := g.BindCall(site, limit, analysis.TargetProof{Target: target, Confidence: confidence, Basis: basis}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// A file-local binding can identify a package function while other files
// contribute competing declarations. Consume the complete namespace membership.
func functionTargets(f analysis.Facts, site *analysis.CallSite, call analysis.Call, imports map[string][]string, ns *NamespaceIndex) []Ref {
	var targets []Ref
	seen := map[Ref]bool{}
	add := func(ref Ref) {
		if !ref.IsDeclaration() || seen[ref] || ns.Files[ref.Path].Declarations[ref.Declaration].Kind != "function" {
			return
		}
		if strings.HasSuffix(ref.Path, "_test.go") && !strings.HasSuffix(f.Path, "_test.go") {
			return
		}
		seen[ref] = true
		targets = append(targets, ref)
	}
	if call.Receiver == "" {
		for _, ref := range ns.Namespace(ns.Roots[f.Path]).Members(call.Name) {
			add(ref)
		}
	} else if site.Callee != nil && site.Callee.Basis == "imported_name" {
		for _, t := range site.Callee.Targets {
			add(t.Ref)
		}
		return targets
	}
	if exported(call.Name) {
		alias := call.Receiver
		if alias == "" {
			alias = "."
		}
		for _, p := range imports[alias] {
			for _, ref := range ns.Namespace(ns.Roots[p]).Members(call.Name) {
				add(ref)
			}
		}
	}
	return targets
}
