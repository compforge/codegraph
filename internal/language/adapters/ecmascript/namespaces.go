package ecmascript

import (
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// Qualified namespace access is a lexical binding followed by explicit exports.
// It is never a global search for a same-spelled declaration.
func bindNamespaceUses(f *Facts, exported map[int]bool) {
	member := func(owner int, name string) int {
		target := -1
		for i, d := range f.Declarations {
			if d.Parent == owner && d.Name == name && exported[i] {
				if target >= 0 {
					return -1
				}
				target = i
			}
		}
		return target
	}
	for i := range f.References {
		r := &f.References[i]
		if r.Receiver == "" {
			continue
		}
		parts := strings.Split(r.Receiver, ".")
		bindings := f.Lexical.Lookup(parts[0], r.Span)
		if len(bindings) != 1 || bindings[0].Target < 0 {
			continue
		}
		target := bindings[0].Target
		if f.Declarations[target].Kind != "namespace" {
			continue
		}
		for _, name := range append(parts[1:], r.Name) {
			if f.Declarations[target].Kind != "namespace" {
				target = -1
				break
			}
			target = member(target, name)
			if target < 0 {
				break
			}
		}
		f.RecordLocal(r.Span, target)
	}
	for i := range f.Calls {
		c := &f.Calls[i]
		// An unowned body has neither a static call nor a receiver candidate.
		if c.Receiver == "" || c.Blocked && len(c.Targets) == 0 {
			continue
		}
		for _, r := range f.References {
			if r.Start < c.Start || r.End > c.End || r.Name != c.Name || r.Receiver != c.Receiver {
				continue
			}
			if target, state := f.Local(r); state == ir.Bound && f.Declarations[target].Kind == "function" {
				c.Blocked = false
				c.Targets = nil // namespace membership is not a receiver-dispatch hypothesis
			}
			break
		}
	}
}
