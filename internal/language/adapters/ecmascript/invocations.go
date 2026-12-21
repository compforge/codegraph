package ecmascript

import (
	"context"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// extractInvocations preserves syntax and binding facts without library-specific effects.
// +spec=Invocation facts do not depend on configured resource rules and are safe to cache across consumers.
func extractInvocations(ctx context.Context, f *Facts, tree *gts.Tree, extracted canopy.FactSet) error {
	arguments := syntax.ArgumentsByCall(extracted.CallArguments)
	// All argument spellings share one immutable string, including nested calls.
	source := string(f.Source)
	lang := tree.Language()
	for _, ref := range extracted.Calls {
		if err := ctx.Err(); err != nil {
			return err
		}
		call := ir.Invocation{
			Span: ir.Span{Start: int(ref.StartByte), End: int(ref.EndByte)},
			Name: ref.Name, Receiver: ref.Receiver, Constructor: ref.Kind == "constructor",
		}
		// Canopy keys arguments by the original parser span, including
		// an await prefix that may be outside the semantic call.
		args := arguments[call.Span]
		if call.Constructor {
			if call.Name == "" {
				continue
			}
		} else {
			// Ordinary call facts can name a computed callee. Resource rules
			// require a bare identifier or a property on a named receiver.
			n := syntax.NodeAtExactRange(tree.RootNode(), ref.StartByte, ref.EndByte)
			if n == nil {
				continue
			}
			callee, span := syntax.CallExpression(n, lang)
			call.Span = span
			if callee == nil {
				continue
			}
			switch callee.Type(lang) {
			case "identifier":
				call.Receiver = ""
			case "member_expression":
				object, property := callee.ChildByFieldName("object", lang), callee.ChildByFieldName("property", lang)
				if object == nil || property == nil || object.Type(lang) != "identifier" || property.Type(lang) != "property_identifier" {
					continue
				}
				call.Receiver = object.Text(f.Source)
			default:
				continue
			}
		}
		call.Owner = ir.EnclosingDeclaration(*f, call.Span)
		call.Target = invocationTarget(*f, call.Name, call.Receiver, call.Span)
		for _, arg := range args {
			span := ir.Span{Start: int(arg.StartByte), End: int(arg.EndByte)}
			value := ir.Argument{Spread: arg.Spread, Text: source[span.Start:span.End], Span: span}
			if !arg.Spread {
				value.ModuleURL = value.Text == "import.meta.url"
				// Preserve unsupported forms as text; do not pretend to evaluate JS escapes.
				if arg.NodeType == "string" && len(value.Text) >= 2 && !strings.Contains(value.Text, "\\") {
					literal := value.Text[1 : len(value.Text)-1]
					value.Literal = &literal
					if f.Values != nil {
						if f.Values.StringArguments == nil {
							f.Values.StringArguments = make(map[Span]string)
						}
						f.Values.StringArguments[span] = literal
					}
				}
			}
			call.Arguments = append(call.Arguments, value)
		}
		f.Invocations = append(f.Invocations, call)
	}
	return ctx.Err()
}

// Imported identities follow lexical bindings. Unbound bare names are explicit
// global candidates; only caller-provided rules can assign effects to them.
func invocationTarget(f Facts, name, receiver string, use ir.Span) *ir.Callable {
	local := name
	if receiver != "" {
		local = receiver
	}
	site, ok := f.Lexical.ImportAt(local, use, ir.ValueSpace)
	if !ok {
		if receiver == "" && len(f.Lexical.Lookup(name, use)) == 0 {
			return &ir.Callable{Name: name}
		}
		return nil
	}
	imp := f.Imports[site.Import]
	b := imp.Bindings[site.Binding]
	if b.TypeOnly {
		return nil
	}
	if receiver == "" && !b.Namespace && b.Name != "*" {
		return &ir.Callable{Module: imp.Path, Name: b.Name}
	}
	if receiver != "" && (b.Namespace || b.Name == "default") {
		return &ir.Callable{Module: imp.Path, Name: name}
	}
	return nil
}
