package syntax

import (
	"github.com/compforge/codegraph/internal/ir"
)

// LinkCallees joins the member and its immediate receiver to their own
// references while the frontend still owns the syntax table.
// +link=component://docs/ir/README.md#使用位置完整性
func LinkCallees(f *Facts) {
	if len(f.Calls) == 0 {
		return
	}
	targets := make(map[ir.Span]int, len(f.Calls))
	receivers := make(map[ir.Span]int)
	for _, c := range f.Calls {
		if c.Name != "" && c.CalleeExpression.End == 0 {
			targets[c.NameSpan] = 0
			if at, ok := f.ReceiverSpan(c); ok {
				receivers[at] = 0
			}
		}
	}
	for i := range f.References {
		r := &f.References[i]
		if prev, ok := targets[r.Span]; ok && (r.Kind == ir.CallTargetUse || r.Kind == ir.NameUse) {
			r.Kind = ir.CallTargetUse
			targets[r.Span] = uniqueReference(prev, i)
		}
		if prev, ok := receivers[r.Span]; ok && r.IsReceiverName() {
			receivers[r.Span] = uniqueReference(prev, i)
		}
	}
	for i := range f.Calls {
		c := &f.Calls[i]
		c.CalleeReference, c.ReceiverReference = 0, 0
		if c.CalleeExpression.End != 0 {
			continue
		}
		c.CalleeReference = max(0, targets[c.NameSpan])
		if at, ok := f.ReceiverSpan(*c); ok {
			if ref := receivers[at]; ref > 0 && f.References[ref-1].Name == c.Receiver {
				c.ReceiverReference = ref
			}
		}
	}
}

// A second matching reference makes the token ambiguous.
func uniqueReference(previous, index int) int {
	if previous != 0 {
		return -1
	}
	return index + 1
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
