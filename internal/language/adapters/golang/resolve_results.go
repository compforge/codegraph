package golang

import "github.com/compforge/codegraph/internal/ir"

func (c *selectorChecker) callResultTypes(f ir.Facts, result *GoType, methods *methodIndex, limit int) (ir.TypeSet, error) {
	// A variable has its own signature even when the initializer is
	// unavailable. Its stable source can additionally supply type arguments.
	var checked ir.Type
	for _, site := range []Span{result.Callee, result.Site} {
		if site.End == 0 {
			continue
		}
		at := ir.SourceLocation{Path: f.Path, Span: site}
		if shape := c.resultType(at, result.Result); shape != nil {
			checked = structuralType(at.Path, shape)
			if !shape.partial {
				return ir.TypeSet{checked}, nil
			}
		}
		applied, err := c.appliedResult(at, result.Result, methods)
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
func (c *selectorChecker) declaredResults(f ir.Facts, result *GoType, methods *methodIndex, limit int) (ir.TypeSet, error) {
	ctx, files := c.ctx, methods.graph.Scope.Files
	var out ir.TypeSet
	seen := map[Ref]bool{}
	var signature func(ir.Facts, *GoType) error
	declaration := func(target Ref) error {
		if seen[target] {
			return nil
		}
		seen[target] = true
		if sig, ok := methods.graph.Signatures[target]; ok {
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
			targets := methods.graph.Callables[at].Targets
			// A copied package function has a name binding at the selector
			// but the call itself is registered at the local alias.
			if hint.Module != "" && len(targets) == 0 {
				targets = methods.graph.Names[at].Targets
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
