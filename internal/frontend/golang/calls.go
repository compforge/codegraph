package golang

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

func (c *checker) prepareCalls(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	// This is the last Go pass. Other pass closures still reference c until
	// dependency preparation finishes, but the SDK state is no longer needed.
	defer c.Release()
	ns := &NamespaceIndex{packageIndex: c.index, names: g.Resolution.Names}
	in := &g.Resolution.Inputs.Checked
	in.Applications = make(map[ir.SourceLocation]ir.CheckedApplication)
	in.MethodScopes = make(map[string]int)
	scopes := make(map[packageView]int)
	in.LiteralTypes = make(map[ir.SourceLocation]ir.Ref)
	in.CallableFields = make(map[ir.SourceLocation]ir.Ref)
	allowance := g.Remaining(limit)
	var literals []ir.CallOperand
	for _, path := range paths {
		f := g.Scope.Files[path]
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := ir.SourceLocation{Path: path, Span: call.Span}
			app := c.applications[at]
			input := ir.CheckedApplication{
				Disallowed: app.blocksTarget(), Rejected: app.validity == callRejected,
				Builtin: app.fun.IsBuiltin(), UnknownType: !validType(app.fun.Type),
				InTest: strings.HasSuffix(path, "_test.go"),
			}
			if !call.Blocked && call.Receiver != "" {
				input.Selectors = append(input.Selectors, ir.CheckedSelector{At: call.NameSpan})
			}
			for _, method := range usage(call.Extension).Methods {
				selector := ir.CheckedSelector{At: method.at}
				if method.allowName {
					selector.Fallback = method.name
					if _, ok := in.MethodScopes[path]; !ok {
						in.MethodScopes[path] = internMethodScope(in, ns, scopes, f, input.InTest)
					}
				}
				input.Selectors = append(input.Selectors, selector)
			}
			// A local method expression can resemble an imported function
			// until name binding establishes the package namespace.
			for _, hint := range call.Targets {
				if hint.Kind != "method" && hint.Module != "" && len(ns.importedFiles(f)[hint.Module]) == 0 {
					input.Selectors = append(input.Selectors, ir.CheckedSelector{At: hint.NameSpan})
				}
			}
			// A nonempty callable binding costs at least one direct
			// proof even if a selected method takes precedence.
			if !input.Disallowed && len(g.Resolution.Callables[ir.SourceLocation{Path: path, Span: call.CalleeSpan()}].Targets) > 0 {
				allowance--
				if len(app.arguments) > 0 {
					literals = append(literals, ir.CallOperand{Path: path, Call: &f.Calls[site.Ordinal]})
				}
			}
			in.Applications[at] = input
		}
		if err := c.projectFields(ctx, g, f, ns); err != nil {
			return err
		}
	}
	projection := newInterfaceProjection(in, allowance)
	for _, q := range literals {
		if err := ctx.Err(); err != nil {
			return err
		}
		at := q.Location()
		input := in.Applications[at]
		c.projectSlots(g, &projection, &input, q, c.applications[at])
		in.Applications[at] = input
		if in.Truncated {
			return ctx.Err()
		}
	}
	if len(in.MethodSets) == 0 {
		return ctx.Err()
	}
	// Receiver identities are looked up only after all argument types
	// have been interned, including injections in later documents.
	for _, path := range paths {
		f := g.Scope.Files[path]
		for _, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := ir.SourceLocation{Path: path, Span: call.Span}
			app := in.Applications[at]
			app.Receivers = c.interfaceReceivers(f, call, &projection.instances, app.InTest)
			in.Applications[at] = app
		}
	}
	return ctx.Err()
}

// +spec=Preserve package contribution order and test visibility without
// copying the entire package file list into every document's checkpoint.
// +link=component://docs/frontend/go.md#语言能力与限制
func internMethodScope(in *ir.CheckedCallInputs, ns *NamespaceIndex, scopes map[packageView]int, f Facts, tests bool) int {
	root, ok := ns.Roots[f.Path]
	if !ok {
		root = ir.DocumentRef(f.Path)
	}
	view := packageView{root: root, tests: tests}
	if id, ok := scopes[view]; ok {
		return id
	}
	id := len(in.ScopeFiles)
	scopes[view] = id
	in.ScopeFiles = append(in.ScopeFiles, ns.ScopeFiles(f))
	return id
}
