package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (v *valueResolver) objectLookup(read inference.ReadType) types.ObjectLookup {
	return types.ObjectLookup{
		Projection: v.projection(read), AtRead: v.atMemberRead, Members: v.lookupMembers,
		Apparent: func(base ir.Type) (ir.Type, error) { return v.apparentType(base, read) },
		Record: func(base ir.Type) (map[string]bool, bool) {
			shape := v.directProperties(base)
			if shape != nil {
				return shape, true
			}
			// Inherited interface properties can be copied. A class lookup
			// could instead find a method on the prototype.
			ref := base.Symbol.Anchor
			return nil, ref.IsDeclaration() && v.files[ref.Path].Declarations[ref.Declaration].Kind == "interface"
		},
		Literal: v.objectLiteral,
	}
}

func (v *valueResolver) selectNamedProperty(t ir.Type, name string, read inference.ReadType) (ir.Selection, error) {
	selected, err := v.objectLookup(read).Select(t, name)
	if err == nil && selected.Known && !selected.HasResult() {
		_, selected.BuiltinMethod, selected.BuiltinProperty = v.libraryMember(t, name)
		if selected.BuiltinMethod || selected.BuiltinProperty != nil {
			selected.MemberOrigin = pkg.OriginBuiltin
			if v.declarationID(t) != "" {
				selected.MemberOrigin = pkg.OriginExternal
			}
		}
	}
	if err != nil || !selected.Known || selected.HasResult() || len(t.Layers) != 0 || !t.AllowsMember(name) {
		return selected, err
	}
	ref := t.Symbol.Anchor
	if !ref.IsDeclaration() {
		return selected, nil
	}
	f := v.files[ref.Path]
	if f.Values == nil || len(f.Values.ComputedBases) == 0 {
		return selected, nil
	}
	base, ok := f.Values.ComputedBases[f.Declarations[ref.Declaration].NameSpan]
	if !ok {
		return selected, nil
	}
	return v.computedBaseMember(t, base, name, read)
}

// A direct member shadows the computed base. Apply the derived type's
// substitutions before evaluating the filter and looking up a member.
// +link=component://docs/analysis.md#接收者绑定
func (v *valueResolver) computedBaseMember(t ir.Type, expr ir.ValueExpr, name string, read inference.ReadType) (ir.Selection, error) {
	ref := t.Symbol.Anchor
	if v.activeBases[ref] {
		return ir.Selection{}, nil
	}
	if err := v.graph.Values.Charge(1); err != nil {
		return ir.Selection{}, err
	}
	if v.activeBases == nil {
		v.activeBases = map[ir.Ref]bool{}
	}
	v.activeBases[ref] = true
	defer delete(v.activeBases, ref)
	base, err := v.baseApplication(t, expr, read)
	if err != nil {
		return ir.Selection{}, err
	}
	base, err = v.evaluate(base, read)
	if err != nil || !base.Known() {
		return ir.Selection{}, err
	}
	base.Confidence = base.Confidence.Weaker(t.Confidence).Weaker(ir.Constrained)
	lookup := v.inference()
	lookup.Member = v.selectNamedProperty
	return lookup.Lookup(base, name, read)
}

func (v *valueResolver) baseApplication(t ir.Type, expr ir.ValueExpr, read inference.ReadType) (ir.Type, error) {
	ref := t.Symbol.Anchor
	base, err := v.declared(v.files[ref.Path], expr, read)
	if err != nil {
		return ir.Type{}, err
	}
	frames := t.Bindings
	if t.Application.Path != "" {
		frames = append(ir.TypeMapper{v.substitution(ref, t.Application)}, frames...)
	}
	return v.instantiate(base, frames, read)
}

func (v *valueResolver) objectLiteral(site ir.ExpressionKey) (ir.ObjectLiteral, bool) {
	obj, ok := v.files[site.Path].Values.Literals[site.Span]
	return obj, ok
}

func (v *valueResolver) widenProperty(s ir.Selection, name string, read inference.ReadType) (ir.Selection, error) {
	return v.evaluation(read).WidenProperty(s, name, v.objectLiteral)
}

// The written container shape is independent of resolving its element.
// Keep it local to shape checks so it cannot become a value or a dispatch target.
func (v *valueResolver) declaredMemberLayers(t ir.Type, name string) ([]ir.TypeLayer, error) {
	matches, err := v.lookupMembers(t, name)
	if err != nil || len(matches) != 1 {
		return nil, err
	}
	ref := matches[0].Ref
	f := v.files[ref.Path]
	d := f.Declarations[ref.Declaration]
	if f.Values == nil || d.Kind != "property" && d.Kind != "field" {
		return nil, nil
	}
	return f.Values.Values[d.NameSpan].Layers, nil
}

func (v *valueResolver) selectProperty(t ir.Type, name string, read inference.ReadType) (ir.Selection, error) {
	selected, err := v.selectNamedProperty(t, name, read)
	if err != nil || !selected.Known || selected.HasResult() {
		return selected, err
	}
	index, err := v.indexSelection(t, ir.String, name, read)
	if err != nil || !index.Known || index.HasResult() {
		return index, err
	}
	return selected, nil
}

// +spec=A replaceable method retains its declaration for navigation.
// Its current value follows writes just like a literal or indexed field.
// +link=component://docs/analysis.md#成员值流
func (v *valueResolver) atMemberRead(site ir.ExpressionKey, receiver ir.Type, name string, s ir.Selection) (ir.Selection, error) {
	values := v.files[site.Path].Values
	if values == nil || !s.Known {
		return s, nil
	}
	// A destructuring pattern consumes its initializer at that read.
	if expr := values.Values[site.Span]; expr.Op == ir.AliasValue {
		site.Span = expr.Input
	}
	if _, tracked := v.graph.Index.Reaching[site.Path].Members.Loads[site.Span]; !tracked {
		return s, nil
	}
	ok, err := v.tracksMemberWrites(receiver)
	if err == nil && !ok {
		ok, err = v.replaceableMethod(s)
	}
	if err != nil || !ok {
		return s, err
	}
	writes, err := flow.MemberSources(v.graph, site, name)
	if err != nil {
		return ir.Selection{}, err
	}
	if writes != nil {
		if writes.Initial {
			writes.Prior = s.Writes
		}
		s.Writes = writes
	}
	return s, nil
}

// +spec=Receiver alternatives and field origins are independent. A spread
// can omit an empty branch, but an earlier write can still supply its key.
// +link=component://docs/analysis.md#成员值流
func (v *valueResolver) replaceableMethod(s ir.Selection) (bool, error) {
	if len(s.Parts) == 0 {
		if len(s.Members) != 1 {
			return false, nil
		}
		m := s.Members[0]
		return v.files[m.Path].Declarations[m.Declaration].ReplaceableMethod, nil
	}
	if err := v.graph.Values.Charge(len(s.Parts)); err != nil {
		return false, err
	}
	found := false
	for _, part := range s.Parts {
		// An intersection can contain a record unrelated to this method.
		if s.PartsKind() == ir.Intersection && !part.HasResult() {
			continue
		}
		if ok, err := v.replaceableMethod(part); err != nil || !ok {
			return false, err
		}
		found = true
	}
	return found, nil
}

func (v *valueResolver) tracksMemberWrites(t ir.Type) (bool, error) {
	if v.library.Index(t) != nil {
		return true, nil
	}
	if t.Compound != nil && t.Compound.Kind == ir.Union {
		if err := v.graph.Values.Charge(len(t.Compound.Parts)); err != nil {
			return false, err
		}
		for _, part := range t.Compound.Parts {
			if ok, err := v.tracksMemberWrites(part); err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	}
	if values := v.files[t.Structural.Path].Values; values != nil {
		_, ok := values.Literals[t.Structural.Span]
		return ok, nil
	}
	return false, nil
}

// Static and instance members shadow inherited names independently.
// Resolve shadowing before selecting which kinds can supply the next type.
func (v *valueResolver) lookupMembers(t ir.Type, name string) ([]ir.MethodTarget, error) {
	if !t.AllowsMember(name) {
		return nil, nil
	}
	static := wrappedBy(t, ir.ClassValueLayer)
	enum := wrappedBy(t, ir.EnumValueLayer)
	if len(t.Layers) != 0 && !static && !enum {
		return nil, nil
	}
	if path := t.Structural.Path; path != "" {
		indices := v.files[path].Values.Objects[t.Structural.Span][name]
		if len(indices) > v.limit {
			return nil, ir.ErrEdgeLimit
		}
		var matches []ir.MethodTarget
		for _, i := range indices {
			matches = append(matches, ir.MethodTarget{BindingTarget: bindingTarget{Ref: ir.DeclarationRef(path, i), Confidence: t.Confidence}})
		}
		return matches, nil
	}
	if !t.Symbol.Anchor.IsDeclaration() {
		return nil, nil
	}
	roots := []bindingTarget{{Ref: t.Symbol.Anchor, Confidence: t.Confidence}}
	return v.graph.Hierarchy.LookupMember(v.ctx, roots, name, func(r Ref) bool {
		f := v.files[r.Path]
		d := f.Declarations[r.Declaration]
		if enum {
			return d.Kind == "constant" && d.Parent >= 0 && f.Declarations[d.Parent].Kind == "enum"
		}
		if d.Kind == "property" {
			return !static
		}
		return (d.Kind == "field" || d.Kind == "method") && isStatic(f, d) == static
	}, v.limit)
}

// +spec=Check the operation before combining branches. A name shared by a
// field and a method does not establish a callable on a union.
// +link=component://docs/languages.md
func selectUse(files map[string]ir.Facts, selection ir.Selection, use pkg.RelationKind) ir.Selection {
	if use == pkg.Calls && selection.Writes != nil {
		return ir.Selection{}
	}
	if len(selection.Parts) > 0 {
		out := selectCompoundUse(files, selection, use)
		if use == pkg.Reads {
			out.Writes = selection.Writes
		}
		return out
	}
	out := ir.Selection{Receiver: selection.Receiver, Known: selection.Known}
	if use == pkg.Reads || use == pkg.UsesType {
		out.BuiltinProperty = selection.BuiltinProperty
		out.Operand = selection.Operand
		out.OpenIndex = selection.OpenIndex
		out.Writes = selection.Writes
	}
	switch use {
	case pkg.Reads, pkg.Writes, ir.ReadWriteUse, ir.CallTargetUse, pkg.UsesType, ir.NameUse:
		out.Property = selection.Property
	}
	for _, match := range selection.Members {
		d := files[match.Path].Declarations[match.Declaration]
		kind := d.Kind
		// A callee token may read a function-valued field. Only method
		// declarations supply dispatch targets for the call itself.
		if use == pkg.Calls && kind != "method" {
			continue
		}
		if kind == "constant" && use != ir.NameUse && use != pkg.Reads {
			continue
		}
		if kind == "method" {
			switch accessor(d) {
			case "get":
				if use == pkg.Writes || use == ir.ReadWriteUse || use == pkg.Calls {
					continue
				}
			case "set":
				if use != pkg.Writes {
					continue
				}
			default:
				switch use {
				case ir.CallTargetUse, pkg.Calls, pkg.UsesType, pkg.Reads, ir.NameUse:
				case pkg.Writes, ir.ReadWriteUse:
					if !d.ReplaceableMethod {
						continue
					}
				default:
					continue
				}
			}
		}
		if match.Inherited || len(selection.Members) > 1 || kind == "field" || kind == "method" {
			match.Confidence = match.Confidence.Weaker(ir.Constrained)
		}
		out.Members = append(out.Members, match)
	}
	return out
}

// +spec=A fresh literal can lack a sibling's key. Only a read can
// consume that absence. A rejected operation never proves a key absent.
// +link=component://docs/analysis.md#对象字面量
func selectCompoundUse(files map[string]ir.Facts, selection ir.Selection, use pkg.RelationKind) ir.Selection {
	if selection.Optional && use != ir.NameUse && use != pkg.Reads && use != pkg.UsesType {
		return ir.Selection{}
	}
	out := ir.Selection{Receiver: selection.Receiver, Known: selection.Known, Optional: selection.Optional}
	seen := map[Ref]bool{}
	var open, named bool
	for _, part := range selection.Parts {
		selected := selectUse(files, part, use)
		if !selected.HasResult() {
			if selection.Optional && part.Known && (!part.HasResult() || selected.Optional) {
				continue
			}
			if selection.PartsKind() == ir.Union {
				return ir.Selection{}
			}
			continue
		}
		open = open || selected.OpenIndex
		named = named || !selected.OpenIndex
		// Keep each receiver for result inference even when two paths
		// share a declaration instantiated with different type arguments.
		out.Parts = append(out.Parts, selected)
		for _, m := range selected.Members {
			if !seen[m.Ref] {
				seen[m.Ref] = true
				out.Members = append(out.Members, m)
			}
		}
	}
	// +spec=An open index supplies a fallback only when no constituent
	// of the intersection provides the key. A union needs every branch.
	// +link=component://docs/analysis.md#索引签名
	out.OpenIndex = open && !named
	if open && named && selection.PartsKind() == ir.Intersection {
		out.Parts = slices.DeleteFunc(out.Parts, func(p ir.Selection) bool { return p.OpenIndex })
	}
	return out
}

func accessor(d ir.Declaration) string {
	if d.Method != nil {
		for _, m := range d.Method.Modifiers {
			if m.NodeType == "get" || m.NodeType == "set" {
				return m.NodeType
			}
		}
	}
	return ""
}
