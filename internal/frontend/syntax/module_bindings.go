package syntax

import (
	"github.com/compforge/codegraph/internal/ir"
)

func BindModuleReferences(f *Facts) {
	callees := make(map[ir.Span]bool, len(f.Calls))
	for i := range f.Calls {
		c := &f.Calls[i]
		if c.Name != "" {
			callees[c.NameSpan] = true
		}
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
		if callees[r.Span] && r.Kind == ir.NameUse {
			r.Kind = ir.CallTargetUse
		}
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
}
