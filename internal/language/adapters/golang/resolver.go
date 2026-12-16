package golang

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

type session struct {
	scope   analysis.BuildScope
	methods *methodIndex
}

func (s *session) contracts(ctx context.Context, g *analysis.SemanticGraph, limit int) ([]Edge, error) {
	return resolveImplementations(ctx, g.Index, s.scope.Names, limit)
}
func (s *session) references(ctx context.Context, result *analysis.SemanticGraph, limit int) error {
	index := result.Index
	s.methods = &methodIndex{namespaces: newNamespaces(index), shared: analysis.NewMethodIndex(index), types: result.Types, addressable: map[*GoType]*GoType{}}
	return resolveReferences(ctx, result, s.scope.Files, s.scope.Names, s.scope.Module, s.methods, limit)
}

func (s *session) calls(ctx context.Context, g *analysis.SemanticGraph, limit int) error {
	files, names, module := s.scope.Files, s.scope.Names, s.scope.Module
	methods := s.methods
	namespaces := methods.namespaces
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := files[name]
		imports := importedFiles(f, namespaces, module)
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !call.Blocked && call.Receiver != "" && len(imports[call.Receiver]) == 0 {
				hints := usage(call.Extension)
				hints.Methods = []methodSelector{{name: call.Name, receivers: []*GoType{{Name: call.Receiver}}}}
				call.Extension = hints
			}
			supplement, err := resolveCallTargets(ctx, f, call, files, module, methods, g.Remaining(limit))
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
