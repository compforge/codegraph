package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Only a unique external name with a declaration in this build can
// supply a forwarded contract. Keep the local module and its source items.
// +link=component://docs/analysis.md#模块导出表
func (e *externalUses) bindForwarded(item ir.ModuleItem, binding ir.ExportBinding) bool {
	if e.environment.Declarations == nil || binding.Boundary != ir.ExportExternal || len(binding.External) == 0 {
		return false
	}
	origin := binding.External[0]
	for _, other := range binding.External[1:] {
		if other.Module != origin.Module || other.Name != origin.Name {
			return false
		}
		origin.TypeOnly = origin.TypeOnly && other.TypeOnly
	}
	origin.TypeOnly = origin.TypeOnly || item.Binding.TypeOnly
	b, ok := e.environment.Declarations.Modules[origin.Module][origin.Name]
	if !ok || b.Type == "" && b.Value == "" {
		return false
	}
	if e.forwarded == nil {
		e.forwarded = make(map[ir.ImportSite]ir.ExternalSymbol)
	}
	e.forwarded[item.Site] = origin
	return true
}

// +spec=Only a visible external import or an unshadowed ambient name can
// introduce a library type. Snapshot-local targets always win.
// +link=component://docs/languages.md#声明环境
func externalDeclaration(f ir.Facts, name, qualifier string, at ir.Span, lookup lookupSpace) pkg.DeclarationBinding {
	e, ok := f.External.(*externalUses)
	if !ok || e.environment.Declarations == nil || f.Lexical == nil || name == "" {
		return pkg.DeclarationBinding{}
	}
	space := lookup.meaning()
	root := name
	if qualifier != "" {
		root = qualifier
	}
	site, imported := f.Lexical.ImportAt(root, at, space.Root(qualifier))
	if imported {
		if symbol, ok := e.forwarded[site]; ok && qualifier == "" && !(symbol.TypeOnly && lookup == valueDeclarations) {
			return e.environment.Declarations.Modules[symbol.Module][symbol.Name]
		}
		if !e.Import(site.Import) {
			return pkg.DeclarationBinding{}
		}
		imp := f.Imports[site.Import]
		b := imp.Bindings[site.Binding]
		if b.TypeOnly && lookup == valueDeclarations || b.Namespace != (qualifier != "") {
			return pkg.DeclarationBinding{}
		}
		if !b.Namespace {
			name = b.Name
		}
		return e.environment.Declarations.Modules[imp.Path][name]
	}
	if qualifier != "" || len(f.Lexical.LookupIn(name, at, space)) != 0 || space == ir.TypeSpace && f.Lexical.TypeParameterAt(name, at) {
		return pkg.DeclarationBinding{}
	}
	return e.environment.Declarations.Globals[name]
}

func declarationType(ref string) ir.Type {
	if ref == "" || ref == "?" || ref == "this" {
		return ir.Type{}
	}
	id, layer, nullable := ir.SplitDeclarationType(ref)
	t := ir.Type{Confidence: ir.Constrained, Intrinsic: ir.IntrinsicType(id), Nullable: nullable}
	switch id {
	case "string", "number", "boolean":
	case "?":
		t.Intrinsic = ir.Unknown
	default:
		t.Intrinsic = ir.DeclaredIntrinsic(id)
	}
	if layer != 0 {
		t.Layers = []ir.TypeLayer{layer}
	}
	return t
}

// +spec=The receiver owns the argument site. A constructor producing
// a different type cannot lend its own slots to that result.
// +link=component://docs/languages.md#声明环境
func (v *valueResolver) declarationInstance(f ir.Facts, expr ir.ValueExpr, b pkg.DeclarationBinding) ir.Type {
	if expr.Op == ir.ConstructedType && b.Construct != b.Type {
		return declarationType(b.Construct)
	}
	t := declarationType(b.Type)
	id := t.DeclarationID()
	if id == "" || expr.Application.End == 0 || len(f.Values.TypeArguments[expr.Application]) == 0 {
		return t
	}
	if len(v.graph.Scope.Resolution.TypeScriptDeclarations.Types[id].ReceiverResults) > 0 {
		t.Application = ir.SourceLocation{Path: f.Path, Span: expr.Application}
	}
	return t
}

// External clauses are deliberately absent from CandidateTypes. Keep the
// constructor's instance model without manufacturing a repository edge.
func recordDeclarationBases(g *ir.Graph, f ir.Facts) {
	for _, h := range f.TypeRelations {
		if h.Kind != "extends" || h.Blocked || h.Owner < 0 || f.Declarations[h.Owner].Kind != "class" {
			continue
		}
		b := externalDeclaration(f, h.Name, h.Module, h.Span, valueDeclarations)
		if id := declarationType(b.Construct).DeclarationID(); id != "" {
			if g.DeclarationBases == nil {
				g.DeclarationBases = map[ir.Ref]string{}
			}
			g.DeclarationBases[ir.DeclarationRef(f.Path, h.Owner)] = id
		}
	}
}

func (v *valueResolver) declarationID(t ir.Type) string {
	if len(t.Layers) != 0 {
		return ""
	}
	if ref := t.Symbol.Anchor; ref.IsDeclaration() {
		return v.graph.DeclarationBases[ref]
	}
	return t.DeclarationID()
}

// +spec=External declarations use the same symbolic receiver slots
// as library signatures. A local subclass has its own parameter list.
// +link=component://docs/languages.md#声明环境
func (v *valueResolver) declarationMember(receiver ir.Type, name string) (ir.LibraryMethod, bool, *ir.Type) {
	shape := v.graph.Scope.Resolution.TypeScriptDeclarations.Types[v.declarationID(receiver)]
	result := func(ref string) ir.Type {
		t := declarationType(ref)
		if p, ok := shape.ReceiverResults[name]; ok && receiver.DeclarationID() != "" && receiver.Application.Path != "" {
			t.Intrinsic = ""
			t.Parameter = ir.TypeParameter{Model: true, Slot: p.TypeParameter - 1}
			t.Nullable = t.Nullable || p.Nullable
			t.Confidence = ir.Constrained
		}
		return t
	}
	if ref, ok := shape.Methods[name]; ok {
		method := ir.LibraryMethod{}
		if t := result(ref); t.Known() {
			method.Results = []ir.Type{t}
		}
		return method, true, nil
	}
	if ref, ok := shape.Properties[name]; ok {
		field := result(ref)
		return ir.LibraryMethod{}, false, &field
	}
	// +spec=An optional property identifies its declaration even when
	// the read has no usable type. A known result can still be absent.
	// +link=component://docs/languages.md#声明环境
	if ref, ok := shape.OptionalProperties[name]; ok {
		field := result(ref)
		field.Nullable = field.Known()
		// An optional callback has an external call origin when invoked.
		// Its presence and return type are still unknown.
		_, callable := shape.Parameters[name]
		return ir.LibraryMethod{}, callable, &field
	}
	return ir.LibraryMethod{}, false, nil
}

// +spec=All viable signatures must agree on where the result comes from.
// A spread prevents arity selection. A polymorphic this keeps the original
// instance, including any repository overrides and type arguments.
// +link=component://docs/languages.md#声明环境
func (v *valueResolver) declarationResult(f ir.Facts, call ir.ValueExpr, receiver ir.Type, result string, sigs []pkg.DeclarationSignature, read inference.ReadType) (ir.Type, error) {
	if len(sigs) > 0 {
		if call.Spread {
			return ir.Type{}, nil
		}
		cost := len(sigs)
		for _, sig := range sigs {
			cost += len(sig.Options)
		}
		if err := v.graph.Values.Charge(cost); err != nil {
			return ir.Type{}, err
		}
		args := f.Values.Arguments[call.Application]
		match, ok := selectDeclarationSignature(sigs, args, f.Values.Literals)
		if !ok {
			return ir.Type{}, nil
		}
		result = match.Result
		if match.TypeParameter != 0 {
			var t ir.Type
			var err error
			if _, written := f.Values.TypeArguments[call.Application]; written {
				t, err = v.readType(ir.ExpressionKey{Path: f.Path, Span: call.Application, Role: ir.TypeArgument, Slot: match.TypeParameter - 1}, read)
			} else if match.Identity && len(args) == 1 {
				t, err = v.projection(read).InferArgument(f.Path, args, []ir.InferenceConstraint{{Argument: 0}})
			}
			if err != nil || !t.Known() {
				return ir.Type{}, err
			}
			t.Confidence = t.Confidence.Weaker(ir.Constrained)
			return t, nil
		}
	}
	if result == "this" {
		receiver.Confidence = receiver.Confidence.Weaker(ir.Constrained)
		return receiver, nil
	}
	return declarationType(result), nil
}

func selectDeclarationSignature(sigs []pkg.DeclarationSignature, args []ir.Span, literals map[ir.Span]ir.ObjectLiteral) (pkg.DeclarationSignature, bool) {
	var match pkg.DeclarationSignature
	found := false
	for _, s := range sigs {
		if len(args) < s.Min || s.Max >= 0 && len(args) > s.Max || !matchesOptions(s.Options, args, literals) {
			continue
		}
		if found && (match.Result != s.Result || match.TypeParameter != s.TypeParameter || match.Identity != s.Identity) {
			return pkg.DeclarationSignature{}, false
		}
		match, found = s, true
	}
	return match, found
}

// +spec=Only a direct object with known keys can rule out a signature.
// An unknown field value leaves all its alternatives viable.
// +link=component://docs/languages.md#声明环境
func matchesOptions(options []pkg.DeclarationOption, args []ir.Span, literals map[ir.Span]ir.ObjectLiteral) bool {
	for _, opt := range options {
		if opt.Argument >= len(args) {
			continue
		}
		obj, ok := literals[args[opt.Argument]]
		if !ok || obj.Filter != nil || len(obj.Spreads) > 0 || obj.IncompleteKeys {
			continue
		}
		field, exists := obj.Fields[opt.Property]
		if !exists && opt.Required {
			return false
		}
		if lit := field.Literal; lit != nil && (lit.Kind != opt.Kind || lit.Value != opt.Value) {
			return false
		}
	}
	return true
}
