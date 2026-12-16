package project

import (
	"encoding/json"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
)

// PackageJSON retains entry declarations separately from project identity.
// A non-nil Exports map closes the package to unlisted subpaths, even if
// no supported target could be extracted.
type PackageJSON struct {
	Main, Module string
	Exports      map[string]string
}

func (*PackageJSON) Language() string { return "javascript" }

func (x *extraction) packageField(pkg *PackageJSON, key string, n *gts.Node) {
	if x.seen[key] {
		x.issue(n, "duplicate package entry "+key)
		x.f.ImportConfig = nil
		return
	}
	x.seen[key] = true
	var value any
	if json.Unmarshal([]byte(n.Text(x.f.Source)), &value) != nil {
		x.f.ImportConfig = nil
		return
	}
	if key != "exports" {
		text, ok := value.(string)
		if !ok {
			x.issue(n, "unsupported package entry "+key)
			x.f.ImportConfig = nil
			return
		}
		if key == "main" {
			pkg.Main = text
		} else {
			pkg.Module = text
		}
		return
	}
	pkg.Exports = map[string]string{}
	if target, ok := value.(string); ok {
		pkg.Exports["."] = target
		return
	}
	entries, _ := value.(map[string]any)
	for subpath, entry := range entries {
		if !strings.HasPrefix(subpath, ".") {
			pkg.Exports = map[string]string{}
			return
		}
		if target, ok := entry.(string); ok {
			pkg.Exports[subpath] = target
		}
	}
}

func (x *extraction) packageJSON(root *gts.Node) {
	var object *gts.Node
	for i := 0; i < root.NamedChildCount(); i++ {
		if n := root.NamedChild(i); n.Type(x.lang) == "object" {
			object = n
			break
		}
	}
	if object == nil {
		x.issue(root, "package.json must contain an object")
		return
	}
	pkg := &PackageJSON{}
	x.f.ImportConfig = pkg
	for i := 0; i < object.NamedChildCount(); i++ {
		pair := object.NamedChild(i)
		if pair.Type(x.lang) != "pair" || pair.NamedChildCount() < 2 {
			continue
		}
		key, value := pair.NamedChild(0), pair.NamedChild(1)
		var name string
		if json.Unmarshal([]byte(key.Text(x.f.Source)), &name) != nil {
			continue
		}
		switch name {
		case "name", "version":
			if name == "name" {
				x.f.Manifest.Project = true
			}
			var v string
			ok := value.Type(x.lang) == "string" && json.Unmarshal([]byte(value.Text(x.f.Source)), &v) == nil
			x.value(name, value, v, ok)
		case "main", "module", "exports":
			x.packageField(pkg, name, value)
		case "workspaces":
			x.f.Manifest.Workspace = true
		}
	}
}
