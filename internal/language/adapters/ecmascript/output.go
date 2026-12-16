package ecmascript

import (
	"io/fs"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/language/adapters/project"
)

// +spec=`Reverse only a declared TypeScript output layout, without shadowing a captured file or crossing competing layouts.`
// +link=component://docs/languages.md
func (s ModuleResolver) sourceForOutput(name string) string {
	if _, present := s.lookup(name); present || len(s.outputs) == 0 || !fs.ValidPath(name) {
		return ""
	}
	var config, relative string
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		if owner, ok := s.outputs[dir]; ok {
			if owner == "" || config != "" {
				return ""
			}
			config = owner
			relative = strings.TrimPrefix(name, dir+"/")
		}
		if dir == "." {
			break
		}
	}
	if config == "" {
		return ""
	}
	cfg := s.configs[config].(*project.TSConfig)
	opt := cfg.CompilerOptions
	prefix := strings.TrimSuffix(relative, path.Ext(relative))
	var suffixes []string
	switch path.Ext(relative) {
	case ".js":
		suffixes = []string{".ts"}
		if opt.JSX != "preserve" {
			suffixes = append(suffixes, ".tsx")
		}
	case ".jsx":
		if opt.JSX == "preserve" {
			suffixes = []string{".tsx"}
		}
	case ".mjs":
		suffixes = []string{".mts"}
	case ".cjs":
		suffixes = []string{".cts"}
	}
	var candidates []string
	for _, suffix := range suffixes {
		src := path.Join(opt.RootDir, prefix+suffix)
		if strings.HasSuffix(prefix, ".d") || !included(cfg, src) {
			continue
		}
		candidates = append(candidates, path.Join(path.Dir(config), src))
	}
	return s.uniqueSource(candidates)
}

func included(cfg *project.TSConfig, src string) bool {
	for _, file := range cfg.Files {
		if path.Clean(file) == src {
			return true
		}
	}
	for _, pattern := range cfg.Exclude {
		if matchSource(pattern, src, true) {
			return false
		}
	}
	if cfg.Include == nil {
		return cfg.Files == nil
	}
	for _, pattern := range cfg.Include {
		if matchSource(pattern, src, false) {
			return true
		}
	}
	return false
}

// A literal directory includes its subtree. Support a single recursive
// directory segment followed by a filename pattern; fail closed elsewhere.
func matchSource(pattern, src string, unsupported bool) bool {
	pattern = path.Clean(pattern)
	if prefix, tail, ok := strings.Cut(pattern, "**/"); ok {
		if strings.ContainsAny(prefix, "*?[") {
			return unsupported
		}
		if !strings.HasPrefix(src, prefix) {
			return false
		}
		if strings.Contains(tail, "/") || strings.Contains(tail, "**") {
			return unsupported
		}
		src = path.Base(src)
		pattern = tail
	}
	if !strings.ContainsAny(pattern, "*?[") && path.Ext(pattern) == "" {
		return pattern == "." || strings.HasPrefix(src, pattern+"/")
	}
	if strings.Contains(pattern, "**") {
		return unsupported
	}
	match, err := path.Match(pattern, src)
	return match || err != nil && unsupported
}
