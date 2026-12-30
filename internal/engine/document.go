package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/identity"
)

// Document is one source unit, symlink, or opaque gitlink supplied for graph construction.
// It may come from
// a filesystem, a Git revision, or memory; it need not exist on disk.
// Path is a slash-separated, snapshot-relative logical path (fs.ValidPath).
// It supplies identity, language detection, relative-import context, and source
// locations. Content is the complete source at that path, with offsets from zero;
// a gitlink instead supplies its pinned commit and has no source locations.
// Snapshot identity belongs to Graph. Each input is represented by a DocumentNodeKind
// node whose ID matches this document.
// +spec=`The same logical path identifies the same material across input batches; source, symlink and gitlink payloads are mutually exclusive`
// +link=component://docs/document.md
type Document struct {
	Path    string
	Content []byte
	// Gitlink is the full pinned Git commit ID for an opaque submodule entry.
	// Set it only for Git mode 160000; Content must be empty. The caller reads
	// Git metadata. CodeGraph neither opens the checkout nor loads its symbols.
	Gitlink string
	// Symlink preserves the raw slash-separated link target, relative to the
	// entry's parent or absolute. It is mutually exclusive with Content and
	// Gitlink. CodeGraph resolves only within supplied snapshot materials.
	Symlink string
}

// Identifiable has a stable identity within one Graph snapshot.
type Identifiable = identity.Identity

// MaterialKey identifies the exact input to single-document extraction.
// Path participates in language detection and source locations. Digest
// covers the material kind and payload, independently of the path.
type MaterialKey struct {
	Path   string
	Digest [sha256.Size]byte
}

var (
	_ identity.Identity           = Document{}
	_ identity.Keyed[MaterialKey] = Document{}
	_ identity.Keyed[MaterialKey] = Facts{}
)

// ID is the Document node identity for this source document.
func (d Document) ID() string { return graph.DocumentID(d.Path) }

func (d Document) validate() error {
	if !fs.ValidPath(d.Path) {
		return fmt.Errorf("invalid source path %q", d.Path)
	}
	if d.Symlink != "" {
		if d.Path == "." || strings.ContainsRune(d.Symlink, 0) {
			return fmt.Errorf("symlink %s requires an entry path and a non-NUL target", d.Path)
		}
		if len(d.Content) != 0 || d.Gitlink != "" {
			return fmt.Errorf("symlink %s cannot also contain source bytes or a gitlink", d.Path)
		}
		return nil
	}
	if d.Gitlink == "" {
		return nil
	}
	if d.Path == "." {
		return fmt.Errorf("gitlink must name an entry within the snapshot")
	}
	if len(d.Content) != 0 {
		return fmt.Errorf("gitlink %s cannot also contain source bytes", d.Path)
	}
	if len(d.Gitlink) != 40 && len(d.Gitlink) != 64 {
		return fmt.Errorf("gitlink %s requires a full commit object ID", d.Path)
	}
	if _, err := hex.DecodeString(d.Gitlink); err != nil {
		return fmt.Errorf("gitlink %s: invalid commit object ID", d.Path)
	}
	return nil
}

func (d Document) same(other Document) bool {
	return d.Symlink == other.Symlink && d.Gitlink == other.Gitlink && bytes.Equal(d.Content, other.Content)
}

func (d Document) matches(f ir.Facts) bool {
	return d.Symlink == f.Symlink && d.Gitlink == f.Gitlink && bytes.Equal(d.Content, f.Source)
}

func (d Document) isLink() bool { return d.Gitlink != "" || d.Symlink != "" }

func (d Document) size() int64 { return int64(len(d.Content) + len(d.Gitlink) + len(d.Symlink)) }

// Key computes the current material identity without retaining the caller's bytes.
// +spec=The same document ID can refer to different materials across snapshots.
// +link=component://docs/document.md#定位与身份
func (d Document) Key() MaterialKey {
	// Include each payload separately so another material type or link target at
	// the same path can never reuse an extraction from another snapshot.
	h := sha256.New()
	h.Write([]byte(d.Symlink))
	h.Write([]byte{0})
	h.Write([]byte(d.Gitlink))
	h.Write([]byte{0})
	h.Write(d.Content)
	key := MaterialKey{Path: d.Path}
	h.Sum(key.Digest[:0])
	return key
}

// Links occupy a single entry. Descendants cannot also be supplied under that
// path: gitlinks own another snapshot; symlink contents belong at the target.
func validateDocumentBoundaries(documents map[string]Document) error {
	names := make([]string, 0, len(documents))
	for p := range documents {
		names = append(names, p)
	}
	sort.Strings(names)
	for p, d := range documents {
		if !d.isLink() {
			continue
		}
		prefix := p + "/"
		i := sort.SearchStrings(names, prefix)
		if i < len(names) && strings.HasPrefix(names[i], prefix) {
			return fmt.Errorf("link %s is an entry boundary; document %s cannot be its descendant", p, names[i])
		}
	}
	return nil
}

// Capabilities reports only implemented SDK and manifest adapters.
func Capabilities(languages ...string) []Capability {
	if len(languages) == 0 {
		languages = frontend.Registered()
	}
	var out []Capability
	for _, name := range languages {
		adapter := frontend.Lookup(name)
		if adapter.Describe == nil {
			continue
		}
		c := adapter.Describe(name)
		cap := Capability{Language: c.Language, Limitations: c.Limitations, Documentation: c.Documentation, Entrypoints: c.Entrypoints}
		for _, v := range c.Organizations {
			cap.Organizations = append(cap.Organizations, pkg.NodeKind(v))
		}
		for _, v := range c.Declarations {
			cap.Declarations = append(cap.Declarations, pkg.NodeKind(v))
		}
		for _, v := range c.SourceItems {
			cap.SourceItems = append(cap.SourceItems, pkg.NodeKind(v))
		}
		for _, v := range c.References {
			cap.References = append(cap.References, pkg.ReferenceKind(v))
		}
		for _, v := range c.Relations {
			cap.Relations = append(cap.Relations, pkg.RelationKind(v))
		}
		for _, v := range c.Markers {
			cap.Markers = append(cap.Markers, pkg.MarkerKind(v))
		}
		out = append(out, cap)
	}
	return out
}

// Languages lists the supported source and manifest adapters.
func Languages() []string { names := frontend.Registered(); sort.Strings(names); return names }

// Language returns the selected adapter, or an empty string for other documents.
func Language(name string) string { return frontend.Detect(name) }

type Capability struct {
	// Documentation reports support for declaration documentation. Language-specific
	// attachment rules and exclusions are described by Limitations.
	Documentation bool
	// Entrypoints reports support for language-native Node.Entrypoint recognition.
	Entrypoints bool
	// Organizations lists language units assembled from source contributions.
	Organizations []pkg.NodeKind
	Language      string
	Declarations  []pkg.NodeKind
	// SourceItems lists retained import/export item kinds, independent of binding.
	SourceItems []pkg.NodeKind
	// References lists emitted Node.ReferenceKind values, independently of target binding.
	References  []pkg.ReferenceKind
	Relations   []pkg.RelationKind
	Markers     []pkg.MarkerKind
	Limitations []string
}
