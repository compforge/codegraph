package ir

import (
	"context"
	"fmt"
)

// ModuleCallInputs preserves the lexical and object facts consulted by
// module calls. Receiver lookup, joins and application-specific writes
// consume these inputs only when their operands are demanded.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
type ModuleCallInputs struct {
	Shadowed    map[SourceLocation]bool
	Annotations map[SourceLocation][]BindingTarget
	Names       map[ReceiverName]ReceiverBinding
	Objects     map[string]ObjectFlow
}

type ReceiverName struct {
	SourceLocation
	Name, Qualifier string
}

type ReceiverBinding struct {
	Targets []BindingTarget
	// Namespace and import joins bound the intermediate set before
	// duplicate routes collapse. Check it against the live hint budget.
	LookupWidth int
	Truncated   bool
}

// ObjectFlow augments value operands with the order of object copies,
// normal cleanup continuations and the formal slots of simple setters.
// Presence identifies files whose property reads require store proofs,
// including files that happen to have no stores.
type ObjectFlow struct {
	Order                           map[Span][]LiteralPart
	Scopes                          map[Span]int
	Nullish                         map[Span]bool
	CleanupCopies, PostCleanupCalls map[Span]Span
	Setters                         map[Span]SetterSlots
}

type LiteralPart struct {
	Site, Input Span
	Name        string
	Spread      bool
}

type SetterSlots struct {
	Receiver, Value int
	Key             string
}

func (m *ModuleCallInputs) Validate(ctx context.Context, g *Graph) error {
	for at := range m.Shadowed {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !g.Index.validLocation(&at) {
			return fmt.Errorf("%s: invalid shadowed callee %v", at.Path, at.Span)
		}
	}
	for at, targets := range m.Annotations {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !g.Index.validLocation(&at) || !g.Index.validOperands(targets) {
			return fmt.Errorf("%s: invalid receiver annotation %v", at.Path, at.Span)
		}
	}
	for key, b := range m.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if key.Name == "" || b.LookupWidth < 0 || !g.Index.validLocation(&key.SourceLocation) || !g.Index.validOperands(b.Targets) {
			return fmt.Errorf("%s: invalid receiver name %v", key.Path, key.Span)
		}
	}
	for path, obj := range m.Objects {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		if f.Values == nil {
			return fmt.Errorf("%s: missing object operands", path)
		}
		for name, setter := range obj.Setters {
			n := len(f.Values.ParameterSites[name])
			if setter.Key == "" || setter.Receiver < 0 || setter.Receiver >= n || setter.Value < 0 || setter.Value >= n {
				return fmt.Errorf("%s: invalid setter slots at %v", path, name)
			}
		}
		for root, parts := range obj.Order {
			if _, ok := f.Values.Literals[root]; !ok || len(parts) == 0 {
				return fmt.Errorf("%s: invalid object at %v", path, root)
			}
			for _, part := range parts {
				if !inSource(part.Site, f.Source) || !inSource(part.Input, f.Source) {
					return fmt.Errorf("%s: invalid object operand at %v", path, part.Site)
				}
			}
		}
		for root, scope := range obj.Scopes {
			if scope < 0 || !inSource(root, f.Source) {
				return fmt.Errorf("%s: invalid object scope at %v", path, root)
			}
		}
		for site := range obj.Nullish {
			if !inSource(site, f.Source) {
				return fmt.Errorf("%s: invalid nullish operand at %v", path, site)
			}
		}
		for _, regions := range []map[Span]Span{obj.CleanupCopies, obj.PostCleanupCalls} {
			for site, region := range regions {
				if !inSource(site, f.Source) || !inSource(region, f.Source) {
					return fmt.Errorf("%s: invalid cleanup at %v", path, site)
				}
			}
		}
	}
	return nil
}

func (hint CallTarget) ReceiverName(path string, fallback Span) (ReceiverName, bool) {
	name := hint.ReceiverType
	if hint.Kind == "constructor" {
		name = hint.Name
	}
	if hint.NameSpan.End > hint.NameSpan.Start {
		fallback = hint.NameSpan
	}
	return ReceiverName{SourceLocation{Path: path, Span: fallback}, name, hint.Module}, name != ""
}
