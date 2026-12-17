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
	sourceItems
)

func (space lookupSpace) meaning() semantic.BindingSpace {
	if space == typeDeclarations {
		return semantic.TypeSpace
	}
	return semantic.ValueSpace
}

func (space lookupSpace) selectTargets(binding semantic.ExportBinding) []bindingTarget {
	switch space {
	case sourceItems:
		return binding.Items
	case queriedValues:
		return binding.QueriedValues
	case typeDeclarations:
		return binding.Types
	case valueDeclarations:
		return binding.Values
	default:
		return binding.Declarations
	}
}

// A module's export evidence is shared by all importers. Weaken a private
// copy only when the import route requires it.
func (b moduleBinder) lookupExports(paths []string, confidence semantic.Confidence, name string, space lookupSpace) ([]bindingTarget, error) {
	var out []bindingTarget
	for _, path := range paths {
		if err := b.ctx.Err(); err != nil {
			return nil, err
		}
		binding := b.namespaces.Exports[semantic.ExportKey{Path: path, Name: name}]
		targets := space.selectTargets(binding)
		if len(targets) > b.limit-len(out) {
			return nil, ErrEdgeLimit
		}
		if len(paths) == 1 && confidence == semantic.Exact {
			return targets, nil
		}
		for _, target := range targets {
			target.Confidence = target.Confidence.Weaker(confidence)
			out = append(out, target)
		}
	}
	return uniqueBindingTargets(out), nil
}

// +spec=Select the visible source item before looking through its linked exports.
// +case=component://tests/semantics/import_identity_test.go
// +link=component://docs/compiler.md
func (b moduleBinder) useImportTargets(f semantic.Facts, name, receiver string, span semantic.Span, space lookupSpace) ([]bindingTarget, semantic.MatchState, error) {
	local := name
	if receiver != "" {
		local = receiver
	}
	if item, ok := f.Lexical.InlineImport(span); ok {
		return b.itemTargets(item.Ref(f.Path), name, receiver != "", space)
	}
	if recv, ok := f.MemberReceivers[span]; receiver != "" && ok {
		span = recv
	}
	bs := b.namespaces.VisibleBindings(f, local, span, space.meaning())
	return b.importTargets(f, bs, name, receiver != "", space)
}

func (b moduleBinder) importTargets(f semantic.Facts, bs []semantic.Binding, name string, qualified bool, space lookupSpace) ([]bindingTarget, semantic.MatchState, error) {
	if len(bs) == 0 || len(bs) > 1 && b.namespaces.Reaching[f.Path].Uses == nil {
		return nil, semantic.NotApplicable, nil
	}
	if len(bs) == 1 && bs[0].Kind == "import" {
		return b.itemTargets(bs[0].Item.Ref(f.Path), name, qualified, space)
	}
	var out []bindingTarget
	for _, binding := range bs {
		if binding.Kind != "import" {
			return nil, semantic.NotApplicable, nil
		}
		targets, state, err := b.itemTargets(binding.Item.Ref(f.Path), name, qualified, space)
		if err != nil || state == semantic.NotApplicable {
			return nil, state, err
		}
		if len(targets) > b.limit-len(out) {
			return nil, semantic.Unresolved, ErrEdgeLimit
		}
		for _, t := range targets {
			t.Confidence = t.Confidence.Weaker(semantic.Constrained)
			out = append(out, t)
		}
	}
	out = uniqueBindingTargets(out)
	return out, semantic.TargetState(out), nil
}

func (b moduleBinder) itemTargets(ref Ref, name string, qualified bool, space lookupSpace) ([]bindingTarget, semantic.MatchState, error) {
	bound, ok := b.namespaces.BoundImports[ref]
	if !ok || space == valueDeclarations && bound.TypeOnly {
		return nil, semantic.Unresolved, nil
	}
	targets := space.selectTargets(bound.ExportBinding)
	if qualified {
		if !bound.Namespace {
			return nil, semantic.NotApplicable, nil
		}
		var err error
		targets, err = b.lookupExports(bound.MemberModules, bound.Confidence, name, space)
		if err != nil {
			return nil, semantic.Unresolved, err
		}
	}
	return targets, semantic.TargetState(targets), nil
}

func (b moduleBinder) bindImport(f semantic.Facts, item semantic.ModuleItem) (semantic.BoundImport, error) {
	imp := f.Imports[item.Site.Import]
	paths := b.namespaces.ModulePaths(f, imp)
	confidence := b.namespaces.ImportConfidence(f, imp, len(paths))
	bound := semantic.BoundImport{Confidence: confidence, TypeOnly: item.Binding.TypeOnly}
	if item.Binding.Form == "namespace" {
		bound.Namespace = true
		// Python import a.b loads a.b but binds a. The loaded module
		// proves neither the identity of a nor the members of a.
		if b.namespaces.policy.NestedImport(imp) {
			return bound, nil
		}
		bound.MemberModules = paths
		if len(paths) > b.limit {
			return bound, ErrEdgeLimit
		}
		for _, p := range paths {
			bound.Declarations = append(bound.Declarations, bindingTarget{Ref: b.namespaces.Roots[p], Confidence: confidence})
		}
		bound.Types, bound.QueriedValues = bound.Declarations, bound.Declarations
		if !bound.TypeOnly {
			bound.Values = bound.Declarations
		}
		return bound, nil
	}
	for _, view := range []struct {
		space lookupSpace
		dest  *[]bindingTarget
	}{
		{allDeclarations, &bound.Declarations}, {typeDeclarations, &bound.Types},
		{queriedValues, &bound.QueriedValues}, {valueDeclarations, &bound.Values}, {sourceItems, &bound.Items},
	} {
		if bound.TypeOnly && view.space == valueDeclarations {
			continue
		}
		targets, err := b.lookupExports(paths, confidence, item.Binding.ImportedName, view.space)
		if err != nil {
			return bound, err
		}
		*view.dest = targets
	}
	return bound, nil
}

func (b moduleBinder) importEdges(f semantic.Facts) ([]Edge, []Issue, error) {
	var edges []Edge
	var issues []Issue
	for _, item := range b.namespaces.ModuleItems[f.Path] {
		if err := b.ctx.Err(); err != nil {
			return nil, nil, err
		}
		if item.Site.Binding < 0 || item.Binding.Form == "wildcard" || f.External != nil && f.External.Import(item.Site.Import) {
			continue
		}
		bound, err := b.bindImport(f, item)
		if err != nil {
			return nil, nil, err
		}
		b.namespaces.BoundImports[item.Ref] = bound
		if item.Binding.Form == "namespace" {
			continue
		}
		span := f.Imports[item.Site.Import].Bindings[item.Site.Binding].Span
		if len(bound.Declarations) == 0 {
			issues = append(issues, Issue{Path: f.Path, Code: "unresolved_import_binding", Reference: item.Binding.ImportedName, Relation: "imports", Span: span})
		}
		basis := "named_import"
		if item.Kind == "Export" {
			basis = "re_export"
		}
		for _, target := range bound.Declarations {
			if len(edges) >= b.limit {
				return nil, nil, ErrEdgeLimit
			}
			edges = append(edges, Edge{Source: semantic.SourceRef(f.Path, item.Owner), Target: target.Ref, Kind: "imports", Confidence: target.Confidence, Basis: basis, Path: f.Path, Span: span})
		}
	}
	return edges, issues, nil
}
