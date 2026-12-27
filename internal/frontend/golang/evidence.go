package golang

import (
	"github.com/compforge/codegraph/internal/compiler/ir"
)

type GoType struct {
	pointerReceiver    bool         // partial selection when the SDK has no usable receiver
	symbol             *ir.SymbolID // SDK-projected named type, including inside a container from another file
	Site               Span         // identifier of a callable, member or type operand
	Kind, Name, Module string
	Parameter          *ir.TypeParameter  // lexical type parameter, independent of its spelling
	Arguments          []*GoType          // source or SDK arguments in slot order, nil for unavailable SDK operands
	Pointer            bool               // pointer type or explicit address expression
	Addressable        bool               // value can supply an implicit pointer receiver
	Slice              bool               // a slice element remains addressable even for a temporary slice
	partial            bool               // an SDK projection has an unavailable component
	structFile         string             // declaring file of an anonymous SDK struct
	Fields             map[string]*GoType // field types of a structural receiver
	Embedded           []*GoType          // direct struct embeddings, in the declaring document
	Parameters         []*GoType          // direct named parameter types; nil for unsupported syntax
	Results            []*GoType          // declared result types in signature order
	Result             int                // selected result of a call projection
	Element, Key       *GoType            // container element and map key types
	Application        Span               // complete call, including indices and arguments
	Callee             Span               // call identifier, independent of the stable source of its value
	Declared           *GoType            // written signature of a stable callable, independent of its source
	Inputs             []*GoType          // operands of member, container and call-result projections
	Target             int                // same-file declaration, -1 when not represented
	Bound              bool               // a lexical binding shadows package-level names
}

func (t *GoType) projected() bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case "result", "member", "element", "receive", "range_key", "range_value":
		return true
	}
	return false
}

func (*GoType) Language() string       { return "go" }
func typeShape(e ir.Extension) *GoType { t, _ := e.(*GoType); return t }

type methodSelector struct {
	at        Span
	name      string
	receivers []*GoType
	allowName bool // only simple variables with no inferred type admit speculative candidates
}

type usageHints struct {
	Literal   Span // function expression copied to this callee, if proven
	Key       *GoType
	Receivers []*GoType
	Methods   []methodSelector // method selectors, including those reached through local callables

}

func (usageHints) Language() string   { return "go" }
func usage(e ir.Extension) usageHints { h, _ := e.(usageHints); return h }
