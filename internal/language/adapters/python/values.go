package python

import "github.com/compforge/codegraph/internal/semantic"

func valueFlow(f *Facts) *semantic.ValueFlow {
	if f.Values == nil {
		f.Values = &semantic.ValueFlow{Values: map[Span]semantic.ValueExpr{}}
	}
	return f.Values
}

// +spec=A single local named assignment may supply a callable candidate. A generator binds the name without proving that its body has run.
// +link=component://docs/compiler.md
func (d *Dialect) bindNamedValues(f *Facts) {
	if len(d.namedValues) == 0 {
		return
	}
	for _, call := range f.Calls {
		if call.Blocked || call.Imported || call.Receiver != "" {
			continue
		}
		bindings := f.Lexical.Lookup(call.Name, call.NameSpan)
		if len(bindings) != 1 {
			continue
		}
		b := bindings[0]
		rhs, ok := d.namedValues[b.NameSite]
		if !ok || b.End > call.Start || f.Lexical.Scopes[b.Scope].Kind != "function" {
			continue
		}
		scope := f.Lexical.ScopeAt(b.NameSite)
		for f.Lexical.Scopes[scope].Kind == "comprehension" {
			scope = f.Lexical.Scopes[scope].Parent
		}
		if scope != b.Scope {
			continue
		}
		values := valueFlow(f).Values
		values[rhs] = semantic.ValueExpr{Op: semantic.ValueName, Name: string(f.Source[rhs.Start:rhs.End])}
		values[b.NameSite] = semantic.ValueExpr{Op: semantic.AliasValue, Input: rhs}
		values[call.NameSpan] = semantic.ValueExpr{Op: semantic.ValueName, Name: call.Name}
	}
}
