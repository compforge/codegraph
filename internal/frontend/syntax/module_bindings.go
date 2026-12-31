package syntax

import (
	"github.com/compforge/codegraph/internal/ir"
)

// LinkCallees resolves syntax while the frontend still owns the reference
// table. Ambiguous tokens and computed expressions have no lexical link.
// +link=component://docs/ir/README.md#共享分析进展
func LinkCallees(f *Facts) {
	if len(f.Calls) == 0 {
		return
	}
	targets := make(map[ir.Span]int, len(f.Calls))
	for _, c := range f.Calls {
		if c.Name != "" && c.CalleeExpression.End == 0 {
			targets[c.NameSpan] = 0
		}
	}
	for i := range f.References {
		r := &f.References[i]
		previous, ok := targets[r.Span]
		if !ok || (r.Kind != ir.CallTargetUse && r.Kind != ir.NameUse) {
			continue
		}
		r.Kind = ir.CallTargetUse
		if previous != 0 {
			targets[r.Span] = -1
		} else {
			targets[r.Span] = i + 1
		}
	}
	for i := range f.Calls {
		c := &f.Calls[i]
		if c.CalleeExpression.End == 0 {
			c.CalleeReference = max(0, targets[c.NameSpan])
		}
	}
}

func BindModuleReferences(f *Facts) {
	for i := range f.Calls {
		c := &f.Calls[i]
		if c.Blocked {
			continue
		}
		// +spec=An inline import already identifies the callee at its
		// selector. It has no lexical receiver to look up or dispatch on.
		// +link=component://docs/frontend/javascript.md#模块绑定
		if _, ok := f.Lexical.InlineImport(c.NameSpan); ok {
			c.Imported = true
			c.Targets = nil
			continue
		}
		name := c.Receiver
		if name == "" {
			name = c.Name
		}
		visible := f.Lexical.LookupIn(name, c.NameSpan, ir.ValueSpace)
		c.Imported = ir.HasImport(visible)
		if c.Receiver != "" && !c.Imported {
			c.Blocked = true
			if len(visible) == 1 {
				for _, hint := range visible[0].Hints {
					hint.Name = c.Name
					c.Targets = append(c.Targets, hint)
				}
			}
			if len(c.Targets) == 0 {
				c.Targets = []ir.CallTarget{{Name: c.Name, Kind: "method", Basis: "method_name"}}
			}
		} else if c.Receiver == "" && (c.Imported || len(visible) == 1 && visible[0].Target >= 0 && f.Declarations[visible[0].Target].Kind == "class") {
			c.Targets = []ir.CallTarget{{Name: c.Name, Kind: "constructor", Basis: "class_call"}}
		}
	}
	for i := range f.References {
		r := &f.References[i]
		if r.Member && r.Receiver == "" {
			f.RecordLocal(r.Span, -1)
			continue
		}
		if r.Receiver != "" {
			visible := f.Lexical.LookupIn(r.Receiver, r.Span, r.Space().Root(r.Receiver))
			if len(visible) > 0 && !ir.HasImport(visible) {
				f.RecordLocal(r.Span, -1)
			}
		}
	}
	LinkCallees(f)
}
