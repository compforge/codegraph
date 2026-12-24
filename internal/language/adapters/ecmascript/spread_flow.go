package ecmascript

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Snapshot only the written slots of the object being spread.
// The lexical read of the source remains independent of its property reads.
// +link=component://docs/analysis.md#成员值流
func (r *flowReader) literal(out []ir.FlowAction, n *ast.Node) []ir.FlowAction {
	v := r.f.Values
	at := r.span(n)
	r.origins[at] = ir.ObjectOrigin{Root: at}
	v.Values[at] = ir.ValueExpr{Op: ir.ObjectValue}
	parts, _ := v.Literals[at].Shape.(literalOrder)
	normal := false
	if len(parts) > 0 && ast.IsBinaryExpression(n.Parent) && n.Parent.AsBinaryExpression().Right == n && ast.IsIdentifier(n.Parent.AsBinaryExpression().Left) && ast.IsExpressionStatement(n.Parent.Parent) {
		block := n.Parent.Parent.Parent
		if ast.IsBlock(block) && ast.IsTryStatement(block.Parent) && block.Parent.AsTryStatement().FinallyBlock == block && ast.IsFunctionOrModuleBlock(block.Parent.Parent) {
			if r.syntax.cleanupCopies == nil {
				r.syntax.cleanupCopies = map[Span]Span{}
				r.syntax.postCleanupCalls = map[Span]Span{}
			}
			r.syntax.cleanupCopies[at] = r.span(block.Parent)
			normal = true
		}
	}
	for i, p := range n.Properties() {
		out = r.actions(out, p)
		if len(parts) == 0 || !parts[i].spread {
			continue
		}
		entry := parts[i]
		root := r.origins[entry.input].Root
		for _, key := range r.written[root] {
			read := ir.FlowAccess{Variable: r.slot(root, key), Span: entry.site, Kind: ir.LoadName, Snapshot: true}
			out = append(out, read)
			if normal {
				read.NormalOnly = true
				out = append(out, read)
			}
		}
	}
	return out
}

// +spec=Only the surviving writers of an imported factory's returned
// literal are operands of a property read. The first location identifies
// the function so the SDK can validate the same application and each RHS.
// +link=component://docs/analysis.md#成员值流
func (operands receiverOperands) factoryPropertyInputs(ctx context.Context, g *ir.Graph, site pkg.MemberSite) ([]pkg.Location, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := g.Scope.Files[site.Path]
	v := f.Values
	if v == nil {
		return nil, nil
	}
	field := v.Values[Span{Start: site.ReceiverStartByte, End: site.ReceiverEndByte}]
	if field.Op != ir.MemberValue || field.Name == "" {
		return nil, nil
	}
	call := v.Values[field.Input]
	if _, spread := v.SpreadPrefixes[field.Input]; spread || call.Op != ir.CallResult || v.Values[call.Input].Op != ir.ValueName {
		return nil, nil
	}
	targets := g.Names[ir.SourceLocation{Path: site.Path, Span: call.Input}].Targets
	if len(targets) != 1 || !targets[0].IsDeclaration() || targets[0].Confidence != ir.Exact || targets[0].Path == site.Path {
		return nil, nil
	}
	t := targets[0]
	owner := g.Scope.Files[t.Path]
	d := owner.Declarations[t.Declaration]
	values := owner.Values
	if d.Kind != "function" || values == nil || values.Reassigned[d.NameSpan] || len(values.MemberWrites) != 0 {
		return nil, nil
	}
	syntax, ok := values.Syntax.(*valueSyntax)
	if !ok || !syntax.literalFactories[d.NameSpan] || len(v.Arguments[field.Input]) != len(values.ParameterSites[d.NameSpan]) {
		return nil, nil
	}
	bs := f.Lexical.Lookup(v.Values[call.Input].Name, call.Input)
	if len(bs) != 1 || !ir.HasImport(bs) || v.Reassigned[bs[0].NameSite] {
		return nil, nil
	}
	paths := g.Index.Modules[f.Imports[bs[0].Item.Import].Key(f.Path)].Documents
	if len(paths) != 1 || paths[0] != t.Path {
		return nil, nil
	}
	if _, cached := operands[t.Path]; !cached {
		if err := g.ChargeFlow(len(owner.StructuredFlow) + len(owner.Calls)); err != nil {
			return nil, err
		}
	}
	root := operands.forFile(owner).returns[d.NameSpan]
	if root.End == 0 {
		return nil, nil
	}
	read := copyReader{resolver: newResolver(ctx, g)}
	fields, err := read.copiedField(t.Path, root, field.Name, Span{}, map[Span]bool{})
	if err != nil || fields.unknown || fields.absent || len(fields.sites) == 0 {
		return nil, err
	}
	if err := g.ChargeFlow(len(fields.sites)); err != nil {
		return nil, err
	}
	out := []pkg.Location{{Path: t.Path, StartByte: d.NameSpan.Start, EndByte: d.NameSpan.End}}
	for _, at := range fields.sites {
		if !contains(root, at) || values.Values[at].Op != ir.ValueName {
			return nil, nil
		}
		local := g.Names[ir.SourceLocation{Path: t.Path, Span: at}].ValueSite
		if local.Path != t.Path || !contains(d.Span, local.Span) || values.Values[local.Span].Op != ir.AliasValue || values.Reassigned[local.Span] || syntax.annotated[local.Span] || !syntax.constructors[values.WriteSources[local.Span]] {
			return nil, nil
		}
		out = append(out, pkg.Location{Path: t.Path, StartByte: at.Start, EndByte: at.End})
	}
	return out, nil
}

// Unwritten call results, type assertions and rest bindings require the
// checker's object shape. A copied slot with stores uses the snapshot.
func (p *receiverFlow) typedSpread(root Span) bool {
	parts, _ := p.values.Literals[root].Shape.(literalOrder)
	for _, part := range parts {
		if !part.spread {
			continue
		}
		expr := p.values.Values[part.input]
		if expr.Op == ir.CallResult {
			return true
		}
		if expr.Op == ir.AliasValue && len(p.values.Alternatives[expr.Input]) == 0 && p.values.Values[p.values.Origins[expr.Input].Root].Op != ir.ObjectValue {
			return true
		}
		if expr.Op == ir.ValueName && !p.syntax.nullish[part.input] {
			decl := p.graph.Names[ir.SourceLocation{Path: p.path, Span: part.input}].ValueSite
			if decl.End != 0 && (p.values.WriteSources[decl.Span].End == 0 || p.values.Reassigned[decl.Span]) {
				return true
			}
		}
	}
	return false
}

type copyReader struct {
	*resolver
	normal Span
}

// +spec=A copy used inside cleanup can observe an implicit exception.
// Only a subsequent direct call from the same top-level block can rule
// out abrupt exits, and only for its unique reaching assignment.
// +link=component://docs/analysis.md#异常控制流
func (r *resolver) copyFor(q operand) copyReader {
	reader := copyReader{resolver: r}
	read := q.path.read
	v := r.graph.Scope.Files[q.Path].Values
	s, ok := v.Syntax.(*valueSyntax)
	if !ok || read.Path != q.Path || q.frame != nil {
		return reader
	}
	region := s.cleanupCopies[q.Span]
	body := s.postCleanupCalls[read.Span]
	if region.End == 0 || body.End == 0 || !contains(body, region) || read.Start < region.End {
		return reader
	}
	defs := r.definitions(ir.SourceLocation{Path: q.Path, Span: v.Values[read.Span].Input})
	if len(defs.Sites) == 1 && !defs.MayBeUnbound && v.WriteSources[defs.Sites[0]] == q.Span {
		reader.normal = q.Span
	}
	return reader
}

type fieldValues struct {
	sites   []Span
	absent  bool
	unknown bool
}

// +spec=Only a missing key can expose an earlier initializer. A present
// undefined value overwrites it even when optional chaining skips the call.
func (r copyReader) copiedField(path string, at Span, key string, spread Span, seen map[Span]bool) (fieldValues, error) {
	gap := fieldValues{unknown: true}
	if err := r.ctx.Err(); err != nil {
		return gap, err
	}
	if err := r.graph.ChargeFlow(1); err != nil {
		return gap, err
	}
	if at.End == 0 || seen[at] {
		return gap, nil
	}
	seen[at] = true
	defer delete(seen, at)
	f := r.graph.Scope.Files[path]
	v := f.Values
	s, _ := v.Syntax.(*valueSyntax)
	if s != nil && s.nullish[at] {
		return fieldValues{absent: true}, nil
	}
	expr := v.Values[at]
	if expr.Op == ir.AliasValue {
		return r.copiedField(path, expr.Input, key, spread, seen)
	}
	if expr.Op == ir.ValueName {
		decl := r.graph.Names[ir.SourceLocation{Path: path, Span: at}].ValueSite
		if decl.Path != path || v.Reassigned[decl.Span] {
			return gap, nil
		}
		source := v.WriteSources[decl.Span]
		if spread.End != 0 {
			root := v.Origins[at].Root
			slot := ir.FlowVariable{Receiver: root, Name: key, Scope: f.Lexical.ScopeAt(root)}
			load := ir.FlowAccess{Variable: slot, Span: spread, Kind: ir.LoadName, Snapshot: true}
			defs, ok := r.graph.Index.Reaching[path].Snapshots[load]
			if ok && r.normal.End != 0 && contains(r.normal, spread) {
				load.NormalOnly = true
				defs, ok = r.graph.Index.Reaching[path].Snapshots[load]
				if !ok {
					return gap, nil
				}
			}
			if ok {
				if defs.MayBeUnbound {
					return gap, nil
				}
				var out fieldValues
				for _, store := range defs.Sites {
					if store == root {
						initial, err := r.copiedField(path, source, key, Span{}, seen)
						if err != nil || initial.unknown {
							return gap, err
						}
						out.absent = initial.absent
						out.sites = append(out.sites, initial.sites...)
					} else if input := v.WriteSources[store]; input.End != 0 {
						out.sites = append(out.sites, input)
					} else {
						return gap, nil
					}
				}
				return out, nil
			}
		}
		if obj, ok := v.Literals[source]; ok && obj.Shape == nil && len(obj.Fields) == 0 {
			return gap, nil
		}
		return r.copiedField(path, source, key, spread, seen)
	}
	if choices := v.Alternatives[at]; len(choices) > 0 {
		var out fieldValues
		for _, choice := range choices {
			next, err := r.copiedField(path, choice, key, spread, seen)
			if err != nil || next.unknown {
				return gap, err
			}
			if err := r.graph.ChargeFlow(len(next.sites)); err != nil {
				return gap, err
			}
			out.absent = out.absent || next.absent
			out.sites = append(out.sites, next.sites...)
		}
		return out, nil
	}
	obj, ok := v.Literals[at]
	if !ok {
		return gap, nil
	}
	parts, ordered := obj.Shape.(literalOrder)
	if !ordered {
		field, exists := obj.Fields[key]
		if !exists {
			return fieldValues{absent: true}, nil
		}
		return fieldValues{sites: []Span{field.Value}}, nil
	}
	return r.copiedParts(path, parts, key, seen)
}

func (r copyReader) copiedParts(path string, parts literalOrder, key string, seen map[Span]bool) (fieldValues, error) {
	gap := fieldValues{unknown: true}
	if err := r.graph.ChargeFlow(len(parts)); err != nil {
		return gap, err
	}
	var out fieldValues
	for i := len(parts) - 1; i >= 0; i-- {
		part := parts[i]
		if part.spread {
			next, err := r.copiedField(path, part.input, key, part.site, seen)
			if err != nil || next.unknown {
				return gap, err
			}
			if err := r.graph.ChargeFlow(len(next.sites)); err != nil {
				return gap, err
			}
			out.sites = append(out.sites, next.sites...)
			if !next.absent {
				return out, nil
			}
		} else if part.name == "" {
			return gap, nil
		} else if part.name == key {
			out.sites = append(out.sites, part.input)
			return out, nil
		}
	}
	out.absent = true
	return out, nil
}
