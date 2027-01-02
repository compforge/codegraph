package ecmascript

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/compiler/analysis/modulecall"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Snapshot only the written slots of the object being spread.
// The lexical read of the source remains independent of its property reads.
// +link=component://docs/compiler/analysis.md#成员值流
func (r *flowReader) literal(out []ir.FlowAction, n *ast.Node) []ir.FlowAction {
	v := r.f.Values
	at := r.span(n)
	v.Origins[at] = ir.ObjectOrigin{Root: at}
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
		if len(parts) == 0 || !parts[i].Spread {
			continue
		}
		entry := parts[i]
		root := v.Origins[entry.Input].Root
		for _, key := range r.written[root] {
			read := ir.FlowAccess{Variable: r.slot(root, key), Span: entry.Site, Kind: ir.LoadName, Snapshot: true}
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
// +link=component://docs/compiler/analysis.md#成员值流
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
	targets := g.Resolution.Names.At(ir.SourceLocation{Path: site.Path, Span: call.Input}).Targets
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
	paths := g.ModuleResolution(f.Path, bs[0].Item.Import).Match().Documents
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
	read := modulecall.NewResolver(ctx, g)
	fields, err := read.CopiedField(t.Path, root, field.Name, Span{})
	if err != nil || fields.Unknown || fields.Absent || len(fields.Sites) == 0 {
		return nil, err
	}
	if err := g.ChargeFlow(len(fields.Sites)); err != nil {
		return nil, err
	}
	out := []pkg.Location{{Path: t.Path, StartByte: d.NameSpan.Start, EndByte: d.NameSpan.End}}
	for _, at := range fields.Sites {
		if !contains(root, at) || values.Values[at].Op != ir.ValueName {
			return nil, nil
		}
		local := g.Resolution.Names.At(ir.SourceLocation{Path: t.Path, Span: at}).ValueSite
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
		if !part.Spread {
			continue
		}
		expr := p.values.Values[part.Input]
		if expr.Op == ir.CallResult {
			return true
		}
		if expr.Op == ir.AliasValue && len(p.values.Alternatives[expr.Input]) == 0 && p.values.Values[p.values.Origins[expr.Input].Root].Op != ir.ObjectValue {
			return true
		}
		if expr.Op == ir.ValueName && !p.syntax.nullish[part.Input] {
			decl := p.graph.Resolution.Names.At(ir.SourceLocation{Path: p.path, Span: part.Input}).ValueSite
			if decl.End != 0 && (p.values.WriteSources[decl.Span].End == 0 || p.values.Reassigned[decl.Span]) {
				return true
			}
		}
	}
	return false
}
