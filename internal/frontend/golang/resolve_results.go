package golang

import (
	"go/types"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=When merged methods have no single complete SDK result, recover
// each instance. The type inferred for a copied method can reflect just
// the first embedded branch, as can a selection on the call's result.
// +link=component://docs/frontend/go.md#不完整的泛型结果
func (c *checker) fromMergedResult(path string, hints []*GoType, conflictsOnly bool) bool {
	if len(c.merged) == 0 {
		return false
	}
	for _, hint := range hints {
		if hint.Kind == "result" {
			at := ir.SourceLocation{Path: path, Span: hint.Site}
			if merged, ok := c.merged[at]; ok && (!conflictsOnly || merged.conflict) {
				return true
			}
		}
		if c.fromMergedResult(path, hint.Inputs, conflictsOnly) {
			return true
		}
	}
	return false
}

func (c *checker) mergedResults(at ir.SourceLocation, slot int, methods *methodIndex, origins []*types.Func) (ir.TypeSet, error) {
	if err := methods.graph.Values.Charge(len(origins)); err != nil {
		return nil, err
	}
	var out ir.TypeSet
	for _, fn := range origins {
		results := fn.Signature().Results()
		if slot >= results.Len() {
			continue
		}
		shape := c.resultShape(results.At(slot).Type())
		if shape == nil || shape.partial {
			applied, err := c.appliedResult(at, slot, methods, fn)
			if err != nil {
				return nil, err
			}
			if applied.Known() {
				out = append(out, applied)
				continue
			}
		}
		if shape != nil {
			out = append(out, structuralType(at.Path, shape))
		}
	}
	return out, nil
}

func (c *checker) callResultTypes(f ir.Facts, result *GoType, methods *methodIndex, limit int) (ir.TypeSet, error) {
	origin := ir.SourceLocation{Path: f.Path, Span: result.Site}
	merged := c.merged[origin]
	// A variable has its own signature even when the initializer is
	// unavailable. Its stable source can additionally supply type arguments.
	var checked ir.Type
	app := c.applications[ir.SourceLocation{Path: f.Path, Span: result.Application}]
	if !merged.conflict {
		t, possible := app.resultAt(result.Result)
		if !possible {
			return nil, nil
		}
		if shape := c.resultShape(t); shape != nil {
			checked = structuralType(f.Path, shape)
			if !shape.partial || app.blocksTarget() {
				return ir.TypeSet{checked}, nil
			}
		} else if app.blocksTarget() {
			return nil, nil
		}
	}
	for _, site := range []Span{result.Callee, result.Site} {
		if site.End == 0 {
			continue
		}
		at := ir.SourceLocation{Path: f.Path, Span: site}
		if merged.conflict && (at == origin || result.Inputs[0].Declared == nil) {
			return c.mergedResults(origin, result.Result, methods, merged.methods)
		}
		if app.result == nil || merged.conflict {
			if shape := c.resultType(at, result.Result); shape != nil {
				checked = structuralType(at.Path, shape)
				if !shape.partial {
					return ir.TypeSet{checked}, nil
				}
			}
		}
		if at == origin && len(merged.methods) > 0 {
			return c.mergedResults(at, result.Result, methods, merged.methods)
		}
		applied, err := c.appliedResult(at, result.Result, methods, nil)
		if err != nil {
			return nil, err
		}
		if applied.Known() {
			return ir.TypeSet{applied}, nil
		}
	}
	out, err := c.declaredResults(f, result, methods, limit)
	if err == nil && len(out) == 0 && checked.Known() {
		return ir.TypeSet{checked}, nil
	}
	return out, err
}

// Declarations and value flow are needed only when the checker could
// not supply the requested result, e.g. an unavailable import or conflict.
func (c *checker) declaredResults(f ir.Facts, result *GoType, methods *methodIndex, limit int) (ir.TypeSet, error) {
	ctx, files := c.ctx, methods.graph.Scope.Files
	var out ir.TypeSet
	seen := map[Ref]bool{}
	var signature func(ir.Facts, *GoType) error
	declaration := func(target Ref) error {
		if seen[target] {
			return nil
		}
		seen[target] = true
		if sig, ok := methods.graph.Preparation.Signatures[target]; ok {
			if result.Result < len(sig.Results) && sig.Results[result.Result].Structural.Shape != nil {
				out = append(out, sig.Results[result.Result])
			}
			return nil
		}
		owner := files[target.Path]
		return signature(owner, typeShape(owner.Declarations[target.Declaration].Extension))
	}
	signature = func(source ir.Facts, hint *GoType) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if hint == nil {
			return nil
		}
		switch hint.Kind {
		case "function":
			if result.Result < len(hint.Results) && hint.Results[result.Result] != nil {
				out = append(out, structuralType(source.Path, hint.Results[result.Result]))
			}
			return nil
		case "function_ref":
			if hint.Declared != nil {
				if err := signature(source, hint.Declared); err != nil {
					return err
				}
			}
			if hint.Bound {
				if hint.Target >= 0 {
					return declaration(ir.SourceRef(source.Path, hint.Target))
				}
				return nil
			}
			at := ir.SourceLocation{Path: source.Path, Span: hint.Site}
			targets := methods.graph.Resolution.Callables[at].Targets
			// A copied package function has a name binding at the selector
			// but the call itself is registered at the local alias.
			if hint.Module != "" && len(targets) == 0 {
				targets = methods.graph.Resolution.Names[at].Targets
			}
			if len(targets) != 0 {
				for _, target := range targets {
					if err := declaration(target.Ref); err != nil {
						return err
					}
				}
				return nil
			}
			fallthrough
		case "member":
			inputs := hint.Inputs
			if hint.Module != "" {
				if len(methods.namespaces.importedFiles(source)[hint.Module]) != 0 {
					return nil
				}
				inputs = qualifierReceiver(hint.Module)
			}
			if c.selectionGaps[ir.SourceLocation{Path: source.Path, Span: hint.Site}] == illegalSelection {
				return nil
			}
			selection, err := methods.selectMember(ctx, source, hint.Site, hint.Name, inputs, limit)
			if err != nil {
				return err
			}
			for _, member := range selection.Members {
				if err := declaration(member.Ref); err != nil {
					return err
				}
			}
			return nil
		}
		for _, value := range methods.receiverValues(source.Path, hint) {
			typ := typeShape(value.Structural.Shape)
			origin := files[value.Structural.Path]
			if typ.Kind == "function" || typ.Kind == "function_ref" {
				if err := signature(origin, typ); err != nil {
					return err
				}
				continue
			}

			for _, target := range goNamedTypeRefs(origin, typ, files, methods.namespaces) {
				if err := declaration(target); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, hint := range result.Inputs {
		if err := signature(f, hint); err != nil {
			return nil, err
		}
	}
	return out, nil
}
