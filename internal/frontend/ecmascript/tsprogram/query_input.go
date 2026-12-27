package tsprogram

import (
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=The queried function need not be imported as a runtime value.
// Require the SDK signature and the named source declaration to agree.
// +link=component://docs/compiler/analysis.md#按需读取签名
func querySignature(c *checker.Checker, query *ast.Node) (*checker.Signature, pkg.Location) {
	if !ast.IsTypeQueryNode(query) || !ast.IsIdentifier(query.AsTypeQueryNode().ExprName) || len(query.TypeArguments()) != 0 {
		return nil, pkg.Location{}
	}
	s := c.GetSymbolAtLocation(query.AsTypeQueryNode().ExprName)
	if s == nil {
		return nil, pkg.Location{}
	}
	d := uniqueValueDeclaration(c.SkipAlias(s))
	if d == nil || !ast.IsFunctionDeclaration(d) || d.Name() == nil {
		return nil, pkg.Location{}
	}
	sigs := c.GetCallSignatures(c.GetTypeFromTypeNode(query))
	if len(sigs) != 1 || sigs[0].Declaration() != d || sigs[0].HasRestParameter() || sigs[0].ThisParameter() != nil {
		return nil, pkg.Location{}
	}
	return sigs[0], sourceName(d)
}

func (b *Batch) parameterQuery(c *checker.Checker, d, fn, call *ast.Node, expected, callback *CheckedValue, out *Expression) error {
	if err := b.charge(); err != nil {
		return err
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() == nil || !ast.IsFunctionDeclaration(sig.Declaration()) || len(sig.Parameters()) != 1 || len(sig.TypeParameters()) != 0 || sig.HasRestParameter() || sig.ThisParameter() != nil || len(call.Arguments()) != 1 || call.Arguments()[0] != fn {
		return nil
	}
	owner := sig.Declaration()
	if len(owner.Parameters()) != 1 || owner.Parameters()[0].Type() == nil {
		return nil
	}
	query := owner.Parameters()[0].Type()
	target, loc := querySignature(c, query)
	if target == nil || loc.Path == "" || c.GetTypeFromTypeNode(query) != c.GetTypeAtPosition(sig, 0) {
		return nil
	}
	i := slices.Index(d.Parent.Parameters(), d)
	if i < 0 || i >= len(target.Parameters()) {
		return nil
	}
	p, _ := parameter(c.GetTypeAtPosition(target, i))
	if p != expected.Parameter {
		return nil
	}
	site := sourceName(owner)
	if site.Path == "" {
		return nil
	}
	key := expressionKey(site.Path, query, ir.ExpressionType)
	input := CheckedValue{Key: key, Declaration: loc}
	out.Inputs = append(out.Inputs, input)
	callback.Inputs = append(callback.Inputs, key)
	out.Signatures = append(out.Signatures, CheckedSignature{Owner: site, Parameters: []CheckedValue{input}, Result: checkedValue(ir.ExpressionKey{}, c.GetReturnTypeOfSignature(sig))})
	return nil
}

// Keep the symbolic operation in the declaration and its evaluated
// result at the invocation. Neither creates a call to the queried name.
func (b *Batch) returnQuery(c *checker.Checker, call *ast.Node, out *Expression) error {
	if len(call.Arguments()) != 0 || len(call.TypeArguments()) != 0 || !ast.IsIdentifier(call.Expression()) {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() == nil || !ast.IsFunctionDeclaration(sig.Declaration()) || len(sig.Parameters()) != 0 || sig.ThisParameter() != nil {
		return nil
	}
	fn := sig.Declaration()
	app := fn.Type()
	if app == nil || !ast.IsTypeReferenceNode(app) || len(app.TypeArguments()) != 1 || len(fn.TypeParameters()) != 0 {
		return nil
	}
	id := app.AsTypeReferenceNode().TypeName
	if !ast.IsIdentifier(id) || id.Text() != "ReturnType" || !bundledSymbol(c.GetSymbolAtLocation(id)) {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	target, loc := querySignature(c, app.TypeArguments()[0])
	if target == nil || loc.Path == "" || len(target.TypeParameters()) != 0 {
		return nil
	}
	t := c.GetReturnTypeOfSignature(target)
	if t != c.GetReturnTypeOfSignature(sig) || t != c.GetTypeAtLocation(call) || t.Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
		return nil
	}
	owner := sourceName(fn)
	if owner.Path == "" {
		return nil
	}
	slot := CheckedValue{Key: expressionKey(owner.Path, app, ir.TypeArgument), Declaration: loc}
	result := checkedValue(ir.ResultKey(loc.Path, ir.Span{Start: loc.StartByte, End: loc.EndByte}), t)
	if result.Declaration.Path == "" && result.Intrinsic == "" {
		return nil
	}
	out.Signatures = append(out.Signatures, CheckedSignature{Owner: owner, Result: CheckedValue{ReturnQuery: true, Application: ir.SourceLocation{Path: slot.Key.Path, Span: slot.Key.Span}}})
	out.Value.Inputs = []ir.ExpressionKey{result.Key, slot.Key}
	out.Inputs = append(out.Inputs, slot, result)
	return nil
}
