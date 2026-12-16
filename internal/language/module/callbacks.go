package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/semantic"
)

// +spec=Contextual callback types require a unique interface member. Resolve type arguments at the application site and concrete parameter types at the declaration site.
// +link=component://docs/languages.md
func (v *valueResolver) callbackType(f semantic.Facts, hint semantic.CallbackParameter, read semantic.ReadType) (semantic.TypeSet, error) {
	contract := hint.Contract
	confidence := semantic.Constrained
	if hint.Callee.Op != 0 {
		targets, err := v.named(f, hint.Callee.Name, "", hint.Callee.Input, exportSearch{valuesOnly: true})
		if err != nil || len(targets) != 1 || !targets[0].IsDeclaration() {
			return nil, err
		}
		target := targets[0]
		f = v.files[target.Path]
		decl := f.Declarations[target.Declaration]
		if f.Values == nil || decl.Kind != "function" && !decl.Callable {
			return nil, nil
		}
		params := f.Values.Parameters[decl.NameSpan]
		if hint.Argument >= len(params) {
			return nil, nil
		}
		contract = params[hint.Argument]
		confidence = confidence.Weaker(target.Confidence)
	}
	if contract.Op != semantic.NamedType {
		return nil, nil
	}
	owner, err := v.declared(f, contract, read)
	if err != nil || !owner.Symbol.Anchor.IsDeclaration() || len(owner.Layers) != 0 {
		return nil, err
	}
	matches, err := v.lookupMembers(owner, hint.Member)
	if err != nil || len(matches) != 1 || matches[0].Inherited {
		return nil, err
	}
	m := matches[0]
	source := v.files[m.Path]
	decl := source.Declarations[m.Declaration]
	if decl.Parent < 0 || source.Values == nil {
		return nil, nil
	}
	parent := source.Declarations[decl.Parent]
	params := source.Values.Parameters[decl.NameSpan]
	if parent.Kind != "interface" || hint.Position >= len(params) {
		return nil, nil
	}
	typ := params[hint.Position]
	if typ.Generic {
		return nil, nil
	}
	if typ.Op == semantic.NamedType && typ.Qualifier == "" {
		if i := slices.Index(source.Values.TypeParameters[parent.NameSpan], typ.Name); i >= 0 {
			site := owner.Application
			if site.Path == "" || len(typ.Layers) != 0 || len(typ.Filters) != 0 {
				return nil, nil
			}
			source = v.files[site.Path]
			args := source.Values.TypeArguments[site.Span]
			if i >= len(args) {
				return nil, nil
			}
			typ = args[i]
		}
	}
	t, err := v.declared(source, typ, read)
	if err != nil || !t.Symbol.Anchor.IsDeclaration() && t.Structural.Path == "" {
		return nil, err
	}
	t.Confidence = t.Confidence.Weaker(confidence).Weaker(m.Confidence)
	return semantic.TypeSet{t}, nil
}
