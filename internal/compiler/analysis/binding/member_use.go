package binding

import (
	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Check the operation before combining branches. A name shared by a
// field and a method does not establish a callable on a union.
// +link=component://docs/frontend/README.md
func SelectUse(files map[string]ir.Facts, selection ir.Selection, use pkg.RelationKind) ir.Selection {
	if len(selection.Parts) > 0 {
		return selectCompoundUse(files, selection, use)
	}
	out := ir.Selection{Receiver: selection.Receiver, Known: selection.Known}
	if use == pkg.Reads || use == pkg.UsesType {
		out.ExternalProperty = selection.ExternalProperty
	}
	switch use {
	case pkg.Reads, pkg.Writes, ir.ReadWriteUse, ir.CallTargetUse, pkg.UsesType, ir.NameUse:
		out.Property = selection.Property
	}
	for _, match := range selection.Members {
		d := files[match.Path].Declarations[match.Declaration]
		kind := d.Kind
		// A callee token may read a function-valued field. Only method
		// declarations supply dispatch targets for the call itself.
		if use == pkg.Calls && kind != "method" {
			continue
		}
		if kind == "constant" && use != ir.NameUse && use != pkg.Reads {
			continue
		}
		if kind == "method" {
			switch d.Accessor {
			case "get":
				if use == pkg.Writes || use == ir.ReadWriteUse || use == pkg.Calls {
					continue
				}
			case "set":
				if use != pkg.Writes {
					continue
				}
			default:
				switch use {
				case ir.CallTargetUse, pkg.Calls, pkg.UsesType, pkg.Reads, ir.NameUse:
				case pkg.Writes, ir.ReadWriteUse:
					if !d.ReplaceableMethod {
						continue
					}
				default:
					continue
				}
			}
		}
		if match.Inherited || len(selection.Members) > 1 || kind == "field" || kind == "method" {
			match.Confidence = match.Confidence.Weaker(ir.Constrained)
		}
		out.Members = append(out.Members, match)
	}
	return out
}

// +spec=A union needs a legal target on every branch for the requested operation.
// +link=component://docs/compiler/analysis.md#复合类型与候选集合
func selectCompoundUse(files map[string]ir.Facts, selection ir.Selection, use pkg.RelationKind) ir.Selection {
	out := ir.Selection{Receiver: selection.Receiver, Known: selection.Known}
	seen := map[ir.Ref]bool{}
	for _, part := range selection.Parts {
		selected := SelectUse(files, part, use)
		if !selected.HasResult() {
			if selection.PartsKind() == ir.Union {
				return ir.Selection{}
			}
			continue
		}
		// Keep each receiver for result inference even when two paths
		// share a declaration instantiated with different type arguments.
		out.Parts = append(out.Parts, selected)
		for _, m := range selected.Members {
			if !seen[m.Ref] {
				seen[m.Ref] = true
				out.Members = append(out.Members, m)
			}
		}
	}
	return out
}

func IsStatic(f ir.Facts, d ir.Declaration) bool {
	return f.Values != nil && f.Values.Static[d.NameSpan]
}
