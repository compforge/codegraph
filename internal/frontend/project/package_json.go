package project

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// PackageJSON retains entry declarations separately from project identity.
// A non-nil Exports map closes the package to unlisted subpaths, even if
// no supported target could be extracted.
type PackageJSON struct {
	Main, Module string
	Exports      map[string]string
}

func (*PackageJSON) Language() string { return "javascript" }

func (x *extraction) packageField(pkg *PackageJSON, key string, n ir.Span, raw json.RawMessage) {
	if x.seen[key] {
		x.issue(n, "duplicate package entry "+key)
		x.f.ImportConfig = nil
		return
	}
	x.seen[key] = true
	var value any
	if json.Unmarshal(raw, &value) != nil {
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

func (x *extraction) packageJSON() error {
	if !json.Valid(x.f.Source) {
		return fmt.Errorf("invalid JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(x.f.Source))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		x.issue(ir.Span{End: len(x.f.Source)}, "package.json must contain an object")
		return nil
	}
	pkg := &PackageJSON{}
	x.f.ImportConfig = pkg
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		var raw json.RawMessage
		if err = decoder.Decode(&raw); err != nil {
			return err
		}
		end := int(decoder.InputOffset())
		at := ir.Span{Start: end - len(raw), End: end}
		name := key.(string)
		switch name {
		case "name", "version":
			if name == "name" {
				x.f.Manifest.Project = true
			}
			var value string
			ok := raw[0] == '"' && json.Unmarshal(raw, &value) == nil
			x.value(name, at, value, ok)
		case "main", "module", "exports":
			x.packageField(pkg, name, at, raw)
		case "workspaces":
			x.f.Manifest.Workspace = true
		}
	}
	return nil
}
