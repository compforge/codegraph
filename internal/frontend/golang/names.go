package golang

import (
	"context"
	"go/types"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=A checked structural member can supply a type without being an
// independent symbol. Keep selection, dispatch and argument analysis intact.
// +link=component://docs/frontend/go.md#引用与类型线索
func (c *checker) structuralMember(site ir.SourceLocation, obj types.Object) bool {
	switch member := obj.(type) {
	case *types.Var:
		if !member.IsField() {
			return false
		}
	case *types.Func:
		if member.Signature().Recv() == nil || len(c.merged[site].methods) != 0 {
			return false
		}
	default:
		return false
	}
	// Grouped declarations can share a position with an ambiguous identity.
	// Missing or illegal selections must still be diagnosed.
	_, represented := c.decls[obj.Pos()]
	return !represented && obj.Pos().IsValid() && (c.selected[site] != nil || c.keys[site].direct)
}

func (c *checker) names(ctx context.Context, result *ir.Graph, names []string, limit int) error {
	defer func() { c.keys = nil }()
	files, ns := result.Scope.Files, &NamespaceIndex{packageIndex: c.index}
	bind := func(path string, ordinal int, targets []Ref, c ir.Confidence, basis string, kind pkg.RelationKind) error {
		if len(targets) > result.Remaining(limit) {
			return ErrEdgeLimit
		}
		b := ir.ReferenceBinding{Basis: basis, Operation: kind}
		for _, target := range targets {
			b.Targets = append(b.Targets, bindingTarget{Ref: target, Confidence: c})
		}
		return result.Bind(files[path], ordinal, b, limit)
	}
	for _, name := range names {
		f := files[name]
		imports := ns.importedFiles(f)
		for ordinal, local := range result.Scope.Resolution.CandidateReferences(f, result.Plan) {
			r := f.References[ordinal]
			if err := ctx.Err(); err != nil {
				return err
			}
			targets := []Ref{}
			confidence, basis := ir.Constrained, "lexical_name"
			site := ir.SourceLocation{Path: name, Span: r.Span}
			obj := c.uses[site]
			if c.structuralMember(site, obj) {
				result.DiscoveryFor(name).References[ordinal].NonSymbol = true
			}
			if r.Member || c.selectionGaps[site] != 0 || c.selected[site] != nil {
				result.DeferSelector(name, ordinal)
				continue
			}
			if key, known := c.keys[site]; known {
				if key.field {
					if key.target.IsDeclaration() {
						targets = append(targets, key.target)
					}
					if err := bind(name, ordinal, targets, ir.Constrained, "composite_field", "writes"); err != nil {
						return err
					}
					continue
				}
			} else if usage(r.Extension).Key != nil {
				var ordinary bool
				var err error
				targets, ordinary, err = goCompositeKeyTargets(ctx, f, r, files, ns, result.Remaining(limit))
				if err != nil {
					return err
				}
				if !ordinary {
					if err := bind(name, ordinal, targets, ir.Constrained, "composite_field", "writes"); err != nil {
						return err
					}
					continue
				}
			}
			if obj != nil {
				if _, ok := obj.(*types.PkgName); ok || obj.Pkg() == nil {
					continue
				}
				ref := c.decls[obj.Pos()]
				if !ref.IsDeclaration() {
					continue
				}
				if ref.Path == name {
					confidence, basis = ir.Exact, "lexical_binding"
				} else if result.Index.Roots[ref.Path] != result.Index.Roots[name] {
					basis = "imported_name"
				}
				checked := []bindingTarget{{Ref: ref, Confidence: confidence}}
				operation := r.UseKind()
				if _, isType := obj.(*types.TypeName); isType {
					if operation != ir.CallTargetUse {
						operation = pkg.UsesType
					}
					if err := result.BindName(site, ir.NameBinding{Targets: checked}, limit); err != nil {
						return err
					}
				} else if operation == pkg.UsesType {
					operation = pkg.Reads
				}
				if err := result.Bind(f, ordinal, ir.ReferenceBinding{Targets: checked, Basis: basis, Operation: operation}, limit); err != nil {
					return err
				}
				continue
			}
			if r.Receiver != "" && len(imports[r.Receiver]) == 0 {
				result.DeferSelector(name, ordinal)
				continue
			}
			target, state := local.Target, local.State
			if state != ir.NotApplicable {
				if state == ir.Bound {
					targets = append(targets, ir.SourceRef(name, target))
					confidence, basis = "exact", "lexical_binding"
				}
			} else if r.Receiver != "" {
				for _, targetPath := range imports[r.Receiver] {
					for i, d := range files[targetPath].Declarations {
						if d.Parent == -1 && d.Receiver == "" && d.Name == r.Name && exported(d.Name) {
							targets = append(targets, ir.SourceRef(targetPath, i))
						}
					}
				}
				basis = "imported_name"
			} else {
				for _, targetPath := range ns.ScopeFiles(f) {
					target := files[targetPath]
					for i, d := range target.Declarations {
						if d.Parent == -1 && d.Receiver == "" && d.Name == r.Name {
							targets = append(targets, ir.SourceRef(targetPath, i))
						}
					}
				}
			}
			// Imported module identifiers are not declaration references themselves.
			moduleName := r.Receiver == "" && len(imports[r.Name]) > 0
			if r.Receiver == "" {
				for _, imp := range f.Imports {
					alias := imp.Alias
					if alias == "" {
						alias = path.Base(imp.Path)
					}
					if alias == r.Name {
						moduleName = true
					}
				}
			}
			if len(targets) > 0 || (state == ir.NotApplicable && !moduleName) {
				if err := bind(name, ordinal, targets, confidence, basis, r.UseKind()); err != nil {
					return err
				}
			}
		}
		bindFunction := func(at Span, symbol, qualifier string, callee *ir.ReferenceBinding) error {
			site := ir.SourceLocation{Path: name, Span: at}
			if _, ok := result.Resolution.Names[site]; ok {
				return nil
			}
			var refs []Ref
			if c.selectionGaps[site] != 0 || c.selected[site] != nil {
				return nil
			}
			if obj := c.uses[site]; obj != nil {
				fn, ok := obj.(*types.Func)
				if !ok || fn.Signature().Recv() != nil {
					return nil
				}
				if ref := c.decls[fn.Origin().Pos()]; ref.IsDeclaration() {
					refs = []Ref{ref}
				}
			} else {
				refs = functionTargets(f, callee, symbol, qualifier, imports, ns)
			}
			if len(refs) == 0 {
				return nil
			}
			confidence := ir.Exact
			if len(refs) > 1 {
				confidence = ir.Constrained
			}
			b := ir.NameBinding{}
			for _, ref := range refs {
				b.Targets = append(b.Targets, bindingTarget{Ref: ref, Confidence: confidence})
			}
			return result.BindName(site, b, limit)
		}
		if f.Values != nil {
			for _, at := range f.Values.CallbackNames {
				if err := ctx.Err(); err != nil {
					return err
				}
				expr := f.Values.Values[at]
				if err := bindFunction(at, expr.Name, expr.Qualifier, nil); err != nil {
					return err
				}
			}
		}
		for call := range result.Scope.Resolution.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !call.Blocked {
				if err := bindFunction(call.NameSpan, call.Name, call.Receiver, result.CalleeBinding(name, call)); err != nil {
					return err
				}
				continue
			}
			for _, hint := range call.Targets {
				if hint.Kind == "function" {
					if err := bindFunction(hint.NameSpan, hint.Name, hint.Module, nil); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// A file-local binding can identify a package function while other files
// contribute competing declarations. Consume the complete namespace membership.
func functionTargets(f ir.Facts, callee *ir.ReferenceBinding, symbol, qualifier string, imports map[string][]string, ns *NamespaceIndex) []Ref {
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
	if qualifier == "" {
		for _, ref := range ns.Namespace(ns.Roots[f.Path]).Members(symbol) {
			add(ref)
		}
	} else if callee != nil && callee.Basis == "imported_name" {
		for _, t := range callee.Targets {
			add(t.Ref)
		}
		return targets
	}
	if exported(symbol) {
		alias := qualifier
		if alias == "" {
			alias = "."
		}
		for _, p := range imports[alias] {
			for _, ref := range ns.Namespace(ns.Roots[p]).Members(symbol) {
				add(ref)
			}
		}
	}
	return targets
}
