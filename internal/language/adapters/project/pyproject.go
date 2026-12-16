package project

import (
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
)

// Keys are decoded by syntax nodes, so quoted keys and dotted/inline tables
// select the same metadata as ordinary [project] sections.
func (x *extraction) keys(n *gts.Node) ([]string, bool) {
	switch n.Type(x.lang) {
	case "bare_key":
		return []string{n.Text(x.f.Source)}, true
	case "quoted_key":
		s, ok := tomlString(n.Text(x.f.Source))
		return []string{s}, ok
	case "dotted_key":
		var out []string
		for i := 0; i < n.NamedChildCount(); i++ {
			k, ok := x.keys(n.NamedChild(i))
			if !ok {
				return nil, false
			}
			out = append(out, k...)
		}
		return out, len(out) > 0
	default:
		return nil, false
	}
}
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
func (x *extraction) toml(n *gts.Node, prefix []string) {
	switch n.Type(x.lang) {
	case "table":
		if n.NamedChildCount() == 0 {
			return
		}
		keys, ok := x.keys(n.NamedChild(0))
		if !ok {
			x.issue(n, "unsupported manifest table key")
			return
		}
		x.section(keys)
		for i := 1; i < n.NamedChildCount(); i++ {
			x.toml(n.NamedChild(i), keys)
		}
		return
	case "table_array_element":
		return // Arrays of tables do not declare any of the selected project fields.
	case "pair":
		if n.NamedChildCount() < 2 {
			return
		}
		keys, ok := x.keys(n.NamedChild(0))
		if !ok {
			x.issue(n, "unsupported manifest key")
			return
		}
		full := append(append([]string{}, prefix...), keys...)
		v := n.NamedChild(1)
		if len(full) > 1 {
			x.section(full[:len(full)-1])
		}
		if v.Type(x.lang) == "inline_table" {
			x.section(full)
			for i := 0; i < v.NamedChildCount(); i++ {
				x.toml(v.NamedChild(i), full)
			}
		}
		if len(full) == 2 && full[0] == "project" && (full[1] == "name" || full[1] == "version") {
			x.f.Manifest.Project = true
			value, ok := tomlString(v.Text(x.f.Source))
			x.value(full[1], v, value, v.Type(x.lang) == "string" && ok)
		}
		return
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		x.toml(n.NamedChild(i), prefix)
	}
}

// Decode single-line TOML strings only after grammar validation. Multiline
// metadata remains an explicit coverage gap instead of being guessed or erased.
func tomlString(raw string) (string, bool) {
	if strings.HasPrefix(raw, "\"\"\"") || strings.HasPrefix(raw, "'''") {
		return "", false
	}
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return raw[1 : len(raw)-1], true
	}
	if len(raw) < 2 || raw[0] != '"' {
		return "", false
	}
	s, err := strconv.Unquote(raw)
	return s, err == nil
}
