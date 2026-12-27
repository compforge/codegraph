package project

import (
	toml "github.com/pelletier/go-toml/v2/unstable"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func (x *extraction) section(keys []string) {
	if len(keys) == 0 {
		return
	}
	if keys[0] == "project" {
		x.f.Manifest.Project = true
	}
	if keys[0] == "build-system" {
		x.f.Manifest.BuildSystem = true
	}
	if len(keys) >= 3 && keys[0] == "tool" && keys[1] == "uv" && keys[2] == "workspace" {
		x.f.Manifest.Workspace = true
	}
}

func (x *extraction) toml() error {
	var parser toml.Parser
	parser.Reset(x.f.Source)
	var table []string
	var visit func(*toml.Node, []string)
	visit = func(n *toml.Node, prefix []string) {
		if n.Kind != toml.Table && n.Kind != toml.ArrayTable && n.Kind != toml.KeyValue {
			return
		}
		if n.Kind != toml.KeyValue {
			prefix = nil
		}
		keys := prefix
		for it := n.Key(); it.Next(); {
			keys = append(keys, string(it.Node().Data))
		}
		x.section(keys)
		if n.Kind != toml.KeyValue {
			table = keys
			return
		}
		v := n.Value()
		if v.Kind == toml.InlineTable {
			for it := v.Children(); it.Next(); {
				visit(it.Node(), keys)
			}
		}
		if len(keys) != 2 || keys[0] != "project" || (keys[1] != "name" && keys[1] != "version") {
			return
		}
		at := ir.Span{Start: int(v.Raw.Offset), End: int(v.Raw.Offset + v.Raw.Length)}
		raw := parser.Raw(v.Raw)
		ok := v.Kind == toml.String && !(len(raw) >= 3 && raw[0] == raw[1] && raw[1] == raw[2])
		value := ""
		if ok {
			value = string(v.Data)
		}
		x.value(keys[1], at, value, ok)
	}
	for parser.NextExpression() {
		visit(parser.Expression(), table)
	}
	return parser.Error()
}
