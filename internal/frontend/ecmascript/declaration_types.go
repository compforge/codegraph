package ecmascript

import (
	"strings"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// splitDeclarationType separates nullability of the whole value from
// its one supported container. Nullability inside a container is not encoded.
func splitDeclarationType(ref string) (id string, layer ir.TypeLayer, nullable bool) {
	if inner, ok := strings.CutPrefix(ref, "Nullable<"); ok {
		if value, ok := strings.CutSuffix(inner, ">"); ok {
			ref, nullable = value, true
		}
	}
	if id, ok := strings.CutSuffix(ref, "[]"); ok {
		return id, ir.ArrayLayer, nullable
	}
	if inner, ok := strings.CutPrefix(ref, "Promise<"); ok {
		if id, ok := strings.CutSuffix(inner, ">"); ok {
			return id, ir.PromiseLayer, nullable
		}
	}
	return ref, 0, nullable
}

// declarationType decodes a snapshot reference. The caller validates
// declaration IDs against the snapshot before any use in analysis.
//
// +spec=Only registered models accept a complete set of atomic arguments.
// Inline operands bind model slots without a synthetic application site.
// +link=component://docs/frontend/typescript.md#声明环境
func declarationType(ref string) ir.Type {
	id, layer, nullable := splitDeclarationType(ref)
	var t ir.Type
	if name, args, applied := strings.Cut(id, "<"); applied {
		model := standard().applications[name]
		width := model.arity
		body, closed := strings.CutSuffix(args, ">")
		if !closed || width == 0 || strings.Count(body, ",")+1 != width {
			return ir.Type{}
		}
		t = ir.Type{Intrinsic: model.kind, Confidence: ir.Constrained}
		t.Operands = make([]ir.Type, 0, width)
		for arg := range strings.SplitSeq(body, ",") {
			value := declarationAtom(arg)
			if !value.Known() {
				return ir.Type{}
			}
			t.Operands = append(t.Operands, value)
		}
	} else if id == "?" && layer != 0 {
		t = ir.Type{Intrinsic: ir.Unknown, Confidence: ir.Constrained}
	} else {
		t = declarationAtom(id)
		if !t.Known() {
			return ir.Type{}
		}
	}
	t.Nullable = nullable
	if layer != 0 {
		t.Layers = []ir.TypeLayer{layer}
	}
	return t
}

func declarationAtom(id string) ir.Type {
	switch id {
	case "", "?", "this":
		return ir.Type{}
	case "string", "number", "boolean":
		return ir.Type{Intrinsic: ir.IntrinsicType(id), Confidence: ir.Constrained}
	}
	if strings.ContainsAny(id, "<>[]") {
		return ir.Type{}
	}
	return ir.Type{Intrinsic: ir.DeclaredIntrinsic(id), Confidence: ir.Constrained}
}
