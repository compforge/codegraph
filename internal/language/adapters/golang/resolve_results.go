package golang

import "github.com/compforge/codegraph/internal/ir"

func (c *selectorChecker) callResultTypes(f ir.Facts, result *GoType, methods *methodIndex, limit int) (ir.TypeSet, error) {
	at := ir.SourceLocation{Path: f.Path, Span: result.Site}
	checked := c.resultType(at, result.Result)
	shape := typeShape(checked.Structural.Shape)
	if shape != nil && !shape.partial {
		return ir.TypeSet{checked}, nil
	}
	applied, err := c.appliedResult(at, result.Result, methods)
	if err != nil {
		return nil, err
	}
	if applied.Known() {
		// Keep the SDK's resolved components when filling a structural
		// result. Named applications still need their own argument slots.
		if declared := typeShape(applied.Structural.Shape); declared != nil && declared.Kind != "" {
			applied.Structural.Shape = c.completeShape(shape, declared)
		}
		return ir.TypeSet{applied}, nil
	}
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
	if shape != nil {
		if len(out) == 0 {
			return ir.TypeSet{checked}, nil
		}
		for i, declared := range out {
			out[i] = structuralType(declared.Structural.Path, c.completeShape(shape, typeShape(declared.Structural.Shape)))
		}
	}
	return out, nil
}

// Fill missing fields and container slots in the declaring document.
// Cache each pair to keep expression identities stable across iterations.
func (c *selectorChecker) completeShape(checked, declared *GoType) *GoType {
	if checked == nil {
		return declared
	}
	if !checked.partial || declared == nil || checked.Kind != declared.Kind {
		return checked
	}
	key := [2]*GoType{checked, declared}
	if merged := c.merged[key]; merged != nil {
		return merged
	}
	out := *checked
	if checked.Kind == "struct" {
		out.Fields = make(map[string]*GoType, len(checked.Fields))
		for name, field := range checked.Fields {
			out.Fields[name] = c.completeShape(field, declared.Fields[name])
		}
	}
	out.Key = c.completeShape(checked.Key, declared.Key)
	out.Element = c.completeShape(checked.Element, declared.Element)
	c.merged[key] = &out
	return &out
}
