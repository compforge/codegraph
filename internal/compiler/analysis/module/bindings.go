package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

type moduleBinder struct {
	ctx         context.Context
	files       map[string]ir.Facts
	limit       int
	namespaces  *NamespaceIndex
	lookupWidth *int
}

func (b moduleBinder) fits(n int) bool {
	if b.lookupWidth != nil {
		*b.lookupWidth = max(*b.lookupWidth, n)
	}
	return n <= b.limit
}

type lookupSpace uint8

const (
	allDeclarations lookupSpace = iota
	typeDeclarations
	namespaceDeclarations
	queriedValues
	valueDeclarations
	sourceItems
)

func (space lookupSpace) meaning() ir.BindingSpace {
	if space == namespaceDeclarations {
		return ir.NamespaceSpace
	}
	if space == typeDeclarations {
		return ir.TypeSpace
	}
	return ir.ValueSpace
}

func (space lookupSpace) selectTargets(binding *ir.BindingTargets) []bindingTarget {
	if binding == nil {
		return nil
	}
	switch space {
	case sourceItems:
		return binding.Items
	case queriedValues:
		return binding.QueriedValues
	case typeDeclarations, namespaceDeclarations:
		return binding.Types
	case valueDeclarations:
		return binding.Values
	default:
		return binding.Declarations
	}
}

// A module's export evidence is shared by all importers. Weaken a private
// copy only when the import route requires it.
func (b moduleBinder) lookupExports(paths []string, confidence ir.Confidence, name string, space lookupSpace) ([]bindingTarget, error) {
	var out []bindingTarget
	for _, path := range paths {
		if err := b.ctx.Err(); err != nil {
			return nil, err
		}
		binding := b.namespaces.Exports[ir.ExportKey{Path: path, Name: name}]
		if binding == nil {
			continue
		}
		targets := space.selectTargets(&binding.BindingTargets)
		if !b.fits(len(out) + len(targets)) {
			return nil, ErrEdgeLimit
		}
		if len(paths) == 1 && confidence == ir.Exact {
			return targets, nil
		}
		for _, target := range targets {
			target.Confidence = target.Confidence.Weaker(confidence)
			out = append(out, target)
		}
	}
	return b.namespaces.UniqueBindingTargets(out), nil
}

// +spec=Select the visible source item before looking through its linked exports.
// +case=component://tests/semantics/import_identity_test.go
// +link=component://docs/compiler/README.md
func (b moduleBinder) useImportTargets(f ir.Facts, name, receiver string, span ir.Span, space lookupSpace) ([]bindingTarget, ir.MatchState, error) {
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
	bs := b.namespaces.VisibleBindings(f, local, span, space.meaning().Root(receiver))
	return b.importTargets(f, bs, name, receiver != "", space)
}

func (b moduleBinder) importTargets(f ir.Facts, bs []ir.Binding, name string, qualified bool, space lookupSpace) ([]bindingTarget, ir.MatchState, error) {
	if len(bs) == 0 || len(bs) > 1 && b.namespaces.Reaching[f.Path].Uses == nil {
		return nil, ir.NotApplicable, nil
	}
	if len(bs) == 1 && bs[0].Kind == "import" {
		return b.itemTargets(bs[0].Item.Ref(f.Path), name, qualified, space)
	}
	var out []bindingTarget
	for _, binding := range bs {
		if binding.Kind != "import" {
			return nil, ir.NotApplicable, nil
		}
		targets, state, err := b.itemTargets(binding.Item.Ref(f.Path), name, qualified, space)
		if err != nil || state == ir.NotApplicable {
			return nil, state, err
		}
		if !b.fits(len(out) + len(targets)) {
			return nil, ir.Unresolved, ErrEdgeLimit
		}
		for _, t := range targets {
			t.Confidence = t.Confidence.Weaker(ir.Constrained)
			out = append(out, t)
		}
	}
	out = b.namespaces.UniqueBindingTargets(out)
	return out, b.namespaces.TargetState(out), nil
}

func (b moduleBinder) itemTargets(ref Ref, name string, qualified bool, space lookupSpace) ([]bindingTarget, ir.MatchState, error) {
	bound, ok := b.namespaces.BoundImports[ref]
	if !ok || space == valueDeclarations && bound.TypeOnly {
		return nil, ir.Unresolved, nil
	}
	targets := space.selectTargets(bound.Targets)
	if qualified {
		if bound.Namespace == nil {
			return nil, ir.NotApplicable, nil
		}
		var err error
		targets, err = b.lookupExports(bound.Namespace.Modules, bound.Namespace.Confidence, name, space)
		if err != nil {
			return nil, ir.Unresolved, err
		}
	}
	return targets, b.namespaces.TargetState(targets), nil
}

func (b moduleBinder) bindImport(f ir.Facts, item ir.ModuleItem) (ir.BoundImport, error) {
	imp := f.Imports[item.Site.Import]
	paths := b.namespaces.ModulePaths(f, imp)
	confidence := b.namespaces.ImportConfidence(f, imp, len(paths))
	bound := ir.BoundImport{TypeOnly: item.Binding.TypeOnly}
	if item.Binding.Form == ir.FormNamespace {
		bound.Namespace = &ir.NamespaceImport{Confidence: confidence}
		// Python import a.b loads a.b but binds a. The loaded module
		// proves neither the identity of a nor the members of a.
		if b.namespaces.policy.NestedImport(imp) {
			return bound, nil
		}
		bound.Namespace.Modules = paths
		if len(paths) > b.limit {
			return bound, ErrEdgeLimit
		}
		if len(paths) > 0 {
			roots := make([]bindingTarget, len(paths))
			for i, p := range paths {
				roots[i] = bindingTarget{Ref: b.namespaces.Roots[p], Confidence: confidence}
			}
			bound.Targets = &ir.BindingTargets{Declarations: roots, Types: roots, QueriedValues: roots}
			if !bound.TypeOnly {
				bound.Targets.Values = roots
			}
		}
		return bound, nil
	}
	var binding *ir.ExportBinding
	if len(paths) == 1 {
		binding = b.namespaces.Exports[ir.ExportKey{Path: paths[0], Name: item.Binding.ImportedName}]
		if binding != nil {
			// Enforce the original lookup width even on a reused projection.
			width := max(len(binding.Declarations), len(binding.Items), len(binding.Types), len(binding.QueriedValues))
			if !bound.TypeOnly {
				width = max(width, len(binding.Values))
			}
			if !b.fits(width) {
				return bound, ErrEdgeLimit
			}
			bound.Targets = b.namespaces.ImportTargets(binding, confidence)
		}
	} else if len(paths) > 1 {
		var err error
		bound.Targets, err = b.mergeImports(paths, confidence, item.Binding)
		if err != nil {
			return bound, err
		}
	}
	if bound.Targets == nil || len(bound.Targets.Declarations) == 0 {
		switch {
		case imp.Form == ir.FormDynamic:
			bound.Failure = "dynamic_specifier"
		case len(paths) == 0:
			bound.Failure = "module_not_loaded"
		case len(paths) > 1:
			bound.Failure = "ambiguous_module"
		default:
			if binding == nil {
				binding = &ir.ExportBinding{}
			}
			if e, ok := b.namespaces.Resolution.External[f.Path].(*externalUses); !ok || !e.bindForwarded(item, binding) {
				bound.Failure = b.exportFailure(paths[0], binding)
			}
		}
	}
	return bound, nil
}

// Multiple source modules require fresh deduplication across the full set.
func (b moduleBinder) mergeImports(paths []string, confidence ir.Confidence, binding ir.ModuleBinding) (*ir.BindingTargets, error) {
	var merged ir.BindingTargets
	for _, view := range []struct {
		space lookupSpace
		dest  *[]bindingTarget
	}{
		{allDeclarations, &merged.Declarations}, {typeDeclarations, &merged.Types},
		{queriedValues, &merged.QueriedValues}, {valueDeclarations, &merged.Values}, {sourceItems, &merged.Items},
	} {
		if binding.TypeOnly && view.space == valueDeclarations {
			continue
		}
		targets, err := b.lookupExports(paths, confidence, binding.ImportedName, view.space)
		if err != nil {
			return nil, err
		}
		*view.dest = targets
	}
	return &merged, nil
}

// +spec=A repository re-export is evidence of a route, not of a repository target.
// +link=component://docs/compiler/analysis.md#模块导出表
func (b moduleBinder) exportFailure(path string, binding *ir.ExportBinding) string {
	switch binding.Boundary {
	case ir.ExportExternal:
		return "external_reexport"
	case ir.ExportUnavailable:
		return "module_not_loaded"
	case 0:
		wildcard := b.namespaces.Exports[ir.ExportKey{Path: path, Wildcard: true}]
		if len(binding.Items) == 0 && (wildcard == nil || wildcard.Boundary == 0) {
			return "export_not_bound"
		}
	}
	return "unresolved_reexport"
}

func (b moduleBinder) importEdges(f ir.Facts) ([]Edge, []Issue, error) {
	var edges []Edge
	var issues []Issue
	for _, item := range b.namespaces.ModuleItems[f.Path] {
		if err := b.ctx.Err(); err != nil {
			return nil, nil, err
		}
		if item.Site.Binding < 0 || item.Binding.Form == ir.FormWildcard || b.namespaces.Resolution.ExternalImport(f.Path, item.Site.Import) {
			continue
		}
		bound, err := b.bindImport(f, item)
		if err != nil {
			return nil, nil, err
		}
		b.namespaces.BoundImports[item.Ref] = bound
		if bound.Namespace != nil {
			continue
		}
		span := f.Imports[item.Site.Import].Bindings[item.Site.Binding].Span
		if bound.Failure != "" {
			b.namespaces.RecordImportFailure(f.Path, item, span, bound.Failure)
			issues = append(issues, Issue{
				Path: f.Path, Span: span, Code: "unresolved_import_binding", Relation: "imports",
				Reference: item.Binding.ImportedName, ImportFailure: bound.Failure,
			})
		}
		basis := "named_import"
		if item.Kind == "Export" {
			basis = "re_export"
		}
		if bound.Targets == nil {
			continue
		}
		for _, target := range bound.Targets.Declarations {
			if len(edges) >= b.limit {
				return nil, nil, ErrEdgeLimit
			}
			edges = append(edges, Edge{Edge: ir.SourceRef(f.Path, item.Owner).To(target.Ref), RelationKind: "imports", Confidence: target.Confidence, Basis: basis, Path: f.Path, Span: span})
		}
	}
	return edges, issues, nil
}
