package ecmascript

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/language/syntax"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"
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
		call := semantic.Invocation{
			Span: semantic.Span{Start: int(ref.StartByte), End: int(ref.EndByte)},
			Name: ref.Name, Receiver: ref.Receiver, Constructor: ref.Kind == "constructor",
		}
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
			callee := n.ChildByFieldName("function", lang)
			if callee == nil {
				continue
			}
			switch callee.Type(lang) {
			case "identifier":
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
		call.Owner = semantic.EnclosingDeclaration(*f, call.Span)
		call.Target = invocationTarget(*f, call.Name, call.Receiver, call.Span)
		for _, arg := range arguments[call.Span] {
			span := semantic.Span{Start: int(arg.StartByte), End: int(arg.EndByte)}
			value := semantic.Argument{Spread: arg.Spread, Text: source[span.Start:span.End], Span: span}
			if !arg.Spread {
				value.ModuleURL = value.Text == "import.meta.url"
				// Preserve unsupported forms as text; do not pretend to evaluate JS escapes.
				if arg.NodeType == "string" && len(value.Text) >= 2 && !strings.Contains(value.Text, "\\") {
					literal := value.Text[1 : len(value.Text)-1]
					value.Literal = &literal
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
func invocationTarget(f Facts, name, receiver string, use semantic.Span) *semantic.Callable {
	local := name
	if receiver != "" {
		local = receiver
	}
	ref, ok := semantic.LocalImport(f, local, use, semantic.ValueSpace)
	if !ok {
		if receiver == "" && len(f.Lexical.Lookup(name, use)) == 0 {
			return &semantic.Callable{Name: name}
		}
		return nil
	}
	for _, item := range semantic.ModuleItems(f) {
		b := item.Binding
		if item.Ref != ref || b.TypeOnly {
			continue
		}
		if receiver == "" && (b.Form == "named" || b.Form == "default") {
			return &semantic.Callable{Module: b.Specifier, Name: b.ImportedName}
		}
		if receiver != "" && (b.Form == "namespace" || b.Form == "default") {
			return &semantic.Callable{Module: b.Specifier, Name: name}
		}
	}
	return nil
}
