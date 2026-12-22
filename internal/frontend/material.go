package frontend

import (
	"bytes"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/language"
)

// BinaryFormat recognizes common binary formats without requiring the body.
// +spec=An archive also carries the binary tag. A directory name or executable bit alone does not classify its contents.
// +link=component://docs/document.md
func BinaryFormat(name string, content []byte) (binary, archive bool) {
	switch strings.ToLower(path.Ext(name)) {
	case ".zip", ".jar", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".zst", ".7z", ".rar":
		return true, true
	case ".bin", ".exe", ".dll", ".so", ".dylib", ".o", ".class", ".wasm", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".pdf":
		return true, false
	}
	header := content[:min(len(content), 512)]
	switch {
	case bytes.HasPrefix(header, []byte("\x1f\x8b\x08")),
		bytes.HasPrefix(header, []byte("PK\x03\x04")),
		bytes.HasPrefix(header, []byte("PK\x05\x06")),
		len(header) >= 263 && string(header[257:263]) == "ustar\x00":
		return true, true
	case bytes.HasPrefix(header, []byte("\x7fELF")),
		bytes.HasPrefix(header, []byte("\xcf\xfa\xed\xfe")),
		bytes.HasPrefix(header, []byte("\xce\xfa\xed\xfe")),
		bytes.HasPrefix(header, []byte("\xfe\xed\xfa\xcf")),
		bytes.HasPrefix(header, []byte("\xfe\xed\xfa\xce")):
		return true, false
	}
	return bytes.IndexByte(header, 0) >= 0, false
}

// MaterialTag classifies recognized file formats independently of grammar support.
// An unrecognized format carries no material tag; it is not assumed to be source.
func MaterialTag(name string) string {
	switch language.Detect(name) {
	case "go", "python", "javascript", "typescript", "tsx":
		return "source"
	case "gomod", "toml", "json":
		return "resource"
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown", ".rst", ".txt":
		return "documentation"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".pdf", ".json", ".json5", ".jsonnet", ".toml", ".yaml", ".yml", ".xml", ".csv", ".ini", ".editorconfig", ".html", ".css", ".scss":
		return "resource"
	}
	return ""
}
