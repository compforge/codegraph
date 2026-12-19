package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

func indexKey(text string) ir.IntrinsicType {
	switch text {
	case "string":
		return ir.String
	case "number":
		return ir.Number
	}
	return ""
}

// +spec=Keep directly written keys cheap. A named domain and the value
// slot are instantiated only when the index is read.
// +link=component://docs/languages.md#索引签名
func (r *typeReader) recordIndex(fact *canopy.TypeExpressionFact, v *ir.ValueExpr) {
	at := Span{Start: int(fact.StartByte), End: int(fact.EndByte)}
	flow := r.f.Values
	if _, ok := flow.Indexes[at]; !ok {
		key := fact.Operands[0]
		index := ir.IndexSignature{Value: ir.ExpressionKey{Path: r.f.Path, Span: at, Role: ir.TypeArgument, Slot: 1}}
		if key.NodeType == "predefined_type" {
			index.Key = indexKey(string(r.f.Source[key.StartByte:key.EndByte]))
			if index.Key == "" {
				return
			}
		} else if index.Names = r.memberKeys(key); len(index.Names) != 0 {
			index.Key = ir.String
			props := map[string]bool{}
			for _, name := range index.Names {
				props[name] = true
			}
			flow.Properties[at] = props
		} else {
			index.Domain = ir.ExpressionKey{Path: r.f.Path, Span: at, Role: ir.TypeArgument}
		}
		flow.Indexes[at] = []ir.IndexSignature{index}
	}
	v.Op, v.Input = ir.ObjectType, at
}

// Canopy retains the annotation operands but does not associate index
// signatures with their owner. Use the grammar fields for that association.
func (r *typeReader) indexSignatures(site, body *gts.Node) {
	if site == nil || body.HasError() {
		return
	}
	flow := r.f.Values
	owner := syntax.NodeSpan(site)
	var indexes []ir.IndexSignature
	for i := 0; i < body.NamedChildCount(); i++ {
		n := body.NamedChild(i)
		if n.Type(r.lang) != "index_signature" {
			continue
		}
		k, v := n.ChildByFieldName("index_type", r.lang), n.ChildByFieldName("type", r.lang)
		if k == nil || v == nil || k.Type(r.lang) != "predefined_type" {
			return
		}
		key := indexKey(k.Text(r.f.Source))
		if key == "" {
			return
		}
		at := syntax.NodeSpan(n)
		flow.TypeArguments[at] = []ir.ValueExpr{r.valueType(v)}
		indexes = append(indexes, ir.IndexSignature{Key: key, Value: ir.ExpressionKey{Path: r.f.Path, Span: at, Role: ir.TypeArgument}})
	}
	if len(indexes) > 0 {
		flow.Indexes[owner] = indexes
	}
}
