package module

import (
	"github.com/compforge/codegraph/internal/ir"
)

func (v *valueResolver) libraryMember(receiver ir.Type, name string) (ir.LibraryMethod, bool, *ir.Type) {
	var model ir.LibraryType
	switch {
	case len(receiver.Layers) > 0:
		model = v.library.Layers[receiver.Layers[0]]
	case !receiver.AllowsMember(name):
		return ir.LibraryMethod{}, false, nil
	case len(receiver.Filters) == 0 && (receiver.Intrinsic == ir.Tuple || receiver.Intrinsic == ir.EmptyArray):
		model = v.library.Layers[ir.ArrayLayer]
	case v.declarationID(receiver) != "":
		return v.declarationMember(receiver, name)
	default:
		model = v.library.Types[receiver.Intrinsic]
	}
	method, ok := model.Methods[name]
	return method, ok, model.Properties[name]
}
