package modulecall

import "github.com/compforge/codegraph/internal/ir"

type copyReader struct {
	*Resolver
	normal Span
}

// +spec=A copy used inside cleanup can observe an implicit exception.
// Only a subsequent direct call from the same top-level block can rule
// out abrupt exits, and only for its unique reaching assignment.
// +link=component://docs/compiler/analysis.md#异常控制流
func (r *Resolver) copyFor(q operand) copyReader {
	reader := copyReader{Resolver: r}
	read := q.path.read
	v := r.graph.Scope.Files[q.Path].Values
	s, ok := r.graph.Resolution.Inputs.Modules.Objects[q.Path]
	if !ok || read.Path != q.Path || q.frame != nil {
		return reader
	}
	region := s.CleanupCopies[q.Span]
	body := s.PostCleanupCalls[read.Span]
	if region.End == 0 || body.End == 0 || !contains(body, region) || read.Start < region.End {
		return reader
	}
	defs := r.Definitions(ir.SourceLocation{Path: q.Path, Span: v.Values[read.Span].Input})
	if len(defs.Sites) == 1 && !defs.MayBeUnbound && v.WriteSources[defs.Sites[0]] == q.Span {
		reader.normal = q.Span
	}
	return reader
}

type FieldValues struct {
	Sites   []Span
	Absent  bool
	Unknown bool
}

// +spec=Only a missing key can expose an earlier initializer. A present
// undefined value overwrites it even when optional chaining skips the call.
func (r copyReader) copiedField(path string, at Span, key string, spread Span, seen map[Span]bool) (FieldValues, error) {
	gap := FieldValues{Unknown: true}
	if err := r.ctx.Err(); err != nil {
		return gap, err
	}
	if err := r.graph.ChargeFlow(1); err != nil {
		return gap, err
	}
	if at.End == 0 || seen[at] {
		return gap, nil
	}
	seen[at] = true
	defer delete(seen, at)
	f := r.graph.Scope.Files[path]
	v := f.Values
	s := r.graph.Resolution.Inputs.Modules.Objects[path]
	if s.Nullish[at] {
		return FieldValues{Absent: true}, nil
	}
	expr := v.Values[at]
	if expr.Op == ir.AliasValue {
		return r.copiedField(path, expr.Input, key, spread, seen)
	}
	if expr.Op == ir.ValueName {
		decl := r.graph.Resolution.Names[ir.SourceLocation{Path: path, Span: at}].ValueSite
		if decl.Path != path || v.Reassigned[decl.Span] {
			return gap, nil
		}
		source := v.WriteSources[decl.Span]
		if spread.End != 0 {
			root := v.Origins[at].Root
			slot := ir.FlowVariable{Receiver: root, Name: key, Scope: s.Scopes[root]}
			load := ir.FlowAccess{Variable: slot, Span: spread, Kind: ir.LoadName, Snapshot: true}
			defs, ok := r.graph.Index.Reaching[path].Snapshots[load]
			if ok && r.normal.End != 0 && contains(r.normal, spread) {
				load.NormalOnly = true
				defs, ok = r.graph.Index.Reaching[path].Snapshots[load]
				if !ok {
					return gap, nil
				}
			}
			if ok {
				if defs.MayBeUnbound {
					return gap, nil
				}
				var out FieldValues
				for _, store := range defs.Sites {
					if store == root {
						initial, err := r.copiedField(path, source, key, Span{}, seen)
						if err != nil || initial.Unknown {
							return gap, err
						}
						out.Absent = initial.Absent
						out.Sites = append(out.Sites, initial.Sites...)
					} else if input := v.WriteSources[store]; input.End != 0 {
						out.Sites = append(out.Sites, input)
					} else {
						return gap, nil
					}
				}
				return out, nil
			}
		}
		if obj, ok := v.Literals[source]; ok && s.Order[source] == nil && len(obj.Fields) == 0 {
			return gap, nil
		}
		return r.copiedField(path, source, key, spread, seen)
	}
	if choices := v.Alternatives[at]; len(choices) > 0 {
		var out FieldValues
		for _, choice := range choices {
			next, err := r.copiedField(path, choice, key, spread, seen)
			if err != nil || next.Unknown {
				return gap, err
			}
			if err := r.graph.ChargeFlow(len(next.Sites)); err != nil {
				return gap, err
			}
			out.Absent = out.Absent || next.Absent
			out.Sites = append(out.Sites, next.Sites...)
		}
		return out, nil
	}
	obj, ok := v.Literals[at]
	if !ok {
		return gap, nil
	}
	parts, ordered := s.Order[at]
	if !ordered {
		field, exists := obj.Fields[key]
		if !exists {
			return FieldValues{Absent: true}, nil
		}
		return FieldValues{Sites: []Span{field.Value}}, nil
	}
	return r.copiedParts(path, parts, key, seen)
}

func (r copyReader) copiedParts(path string, parts []ir.LiteralPart, key string, seen map[Span]bool) (FieldValues, error) {
	gap := FieldValues{Unknown: true}
	if err := r.graph.ChargeFlow(len(parts)); err != nil {
		return gap, err
	}
	var out FieldValues
	for i := len(parts) - 1; i >= 0; i-- {
		part := parts[i]
		if part.Spread {
			next, err := r.copiedField(path, part.Input, key, part.Site, seen)
			if err != nil || next.Unknown {
				return gap, err
			}
			if err := r.graph.ChargeFlow(len(next.Sites)); err != nil {
				return gap, err
			}
			out.Sites = append(out.Sites, next.Sites...)
			if !next.Absent {
				return out, nil
			}
		} else if part.Name == "" {
			return gap, nil
		} else if part.Name == key {
			out.Sites = append(out.Sites, part.Input)
			return out, nil
		}
	}
	out.Absent = true
	return out, nil
}

// CopiedField reads a snapshot during receiver inference.
func (r *Resolver) CopiedField(path string, at Span, key string, spread Span) (FieldValues, error) {
	return copyReader{Resolver: r}.copiedField(path, at, key, spread, map[Span]bool{})
}

// CopiedSuffix tests whether writers after the first spread supply a key.
func (r *Resolver) CopiedSuffix(path string, root Span, parts []ir.LiteralPart, key string) (FieldValues, error) {
	return copyReader{Resolver: r}.copiedParts(path, parts, key, map[Span]bool{root: true})
}

func contains(scope, site Span) bool { return scope.Start <= site.Start && site.End <= scope.End }
