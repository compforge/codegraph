package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

type moduleBinder struct {
	ctx        context.Context
	files      map[string]semantic.Facts
	limit      int
	namespaces *NamespaceIndex
}

type lookupSpace uint8

const (
	allDeclarations lookupSpace = iota
	typeDeclarations
	queriedValues
	valueDeclarations
)

// Importers keep their own confidence. Never mutate the exported evidence
// shared with other modules and later passes.
func (b moduleBinder) importTargets(f semantic.Facts, imp semantic.Import, name string, space lookupSpace) ([]bindingTarget, error) {
	paths := b.namespaces.ModulePaths(f, imp)
	confidence := b.namespaces.ImportConfidence(f, imp, len(paths))
	var out []bindingTarget
	for _, p := range paths {
		if err := b.ctx.Err(); err != nil {
			return nil, err
		}
		binding := b.namespaces.Exports[semantic.ExportKey{Path: p, Name: name}]
		targets := binding.Declarations
		switch space {
		case queriedValues:
			targets = binding.QueriedValues
		case typeDeclarations:
			targets = binding.Types
		case valueDeclarations:
			targets = binding.Values
		}
		if len(targets) > b.limit-len(out) {
			return nil, ErrEdgeLimit
		}
		for _, target := range targets {
			target.Confidence = target.Confidence.Weaker(confidence)
			out = append(out, target)
		}
	}
	return uniqueBindingTargets(out), nil
}

// A named import may cover only a single specifier inside a larger statement.
func (b moduleBinder) useImportTargets(f semantic.Facts, name, receiver string, span, importSite semantic.Span, space lookupSpace) ([]bindingTarget, semantic.MatchState, error) {
	local := name
	if receiver != "" {
		local = receiver
	}
	var out []bindingTarget
	matched := false
	for _, imp := range f.Imports {
		for _, binding := range imp.Bindings {
			if importSite.End > importSite.Start && binding.Span != importSite {
				continue
			}
			if binding.ReExport || binding.Local != local || receiver != "" && !binding.Namespace || space == valueDeclarations && binding.TypeOnly {
				continue
			}
			owner := enclosingDeclaration(f, binding.Span)
			if owner >= 0 && (f.Declarations[owner].Start > span.Start || f.Declarations[owner].End < span.End) {
				continue
			}
			matched = true
			if binding.Namespace && receiver == "" {
				paths := b.namespaces.ModulePaths(f, imp)
				confidence := b.namespaces.ImportConfidence(f, imp, len(paths))
				for _, p := range paths {
					out = append(out, bindingTarget{Ref: b.namespaces.Roots[p], Confidence: confidence})
				}
				continue
			}
			imported := binding.Name
			if binding.Namespace {
				imported = name
			}
			// Unaliased Python dotted imports bind their first segment, not the
			// full module. Do not infer nested runtime attributes from that binding.
			if binding.Namespace && b.namespaces.policy.NestedImport(imp) {
				continue
			}
			targets, err := b.importTargets(f, imp, imported, space)
			if err != nil {
				return nil, semantic.Unresolved, err
			}
			out = append(out, targets...)
			if len(out) > b.limit {
				return nil, semantic.Unresolved, ErrEdgeLimit
			}
		}
	}
	out = uniqueBindingTargets(out)
	if !matched {
		return out, semantic.NotApplicable, nil
	}
	return out, semantic.TargetState(out), nil
}

func (b moduleBinder) importEdges(f semantic.Facts) ([]Edge, []Issue, error) {
	var edges []Edge
	var issues []Issue
	for i, imp := range f.Imports {
		if f.External != nil && f.External.Import(i) {
			continue
		}
		for _, binding := range imp.Bindings {
			if binding.Namespace || binding.Name == "*" {
				continue
			}
			targets, err := b.importTargets(f, imp, binding.Name, allDeclarations)
			if err != nil {
				return nil, nil, err
			}
			if len(targets) == 0 {
				issues = append(issues, Issue{Path: f.Path, Code: "unresolved_import_binding", Reference: binding.Name, Relation: "imports", Span: binding.Span})
			}
			for _, target := range targets {
				if len(edges) >= b.limit {
					return nil, nil, ErrEdgeLimit
				}
				basis := "named_import"
				if binding.ReExport {
					basis = "re_export"
				}
				edges = append(edges, Edge{Source: semantic.SourceRef(f.Path, enclosingDeclaration(f, binding.Span)), Target: target.Ref, Kind: "imports", Confidence: target.Confidence, Basis: basis, Path: f.Path, Span: binding.Span})
			}
		}
	}
	return edges, issues, nil
}
