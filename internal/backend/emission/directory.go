package emission

import (
	"context"
	"fmt"
	"path"

	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Every published symbol with a published document has one physical
// parent, independent of lexical nesting and semantic ownership.
// +link=component://docs/backend/kinds.md#物理归属
func (a *emitter) locate(child, parent string) error {
	c, ok := a.nodes[child]
	if !ok {
		return nil
	}
	p, ok := a.nodes[parent]
	if !ok {
		return nil
	}
	if old, exists := a.parents[child]; exists {
		if old != parent {
			return fmt.Errorf("conflicting physical parents of %s: %s and %s", child, old, parent)
		}
		return nil
	}
	if err := a.reserveRelation(1); err != nil {
		return err
	}
	a.parents[c.ID] = p.ID
	return nil
}

// +spec=Selected endpoints project their direct physical parent. Failed
// parses have a public path but never participate in semantic lookup.
// +link=component://docs/ir/README.md#物理归属
func (a *emitter) publishDocumentStructure(ctx context.Context, failures map[string]pkg.Diagnostic) error {
	a.stage = "directory"
	// Only failed paths need an overlay. Even filtered entries must
	// remain visible to symlink resolution.
	extra := make(map[ir.Ref]bool)
	for p, d := range failures {
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Code != "parse_error" {
			continue
		}
		extra[ir.DocumentRef(p)] = true
		for dir := range ir.Ancestors(p) {
			if extra[dir] || a.index.HasNode(dir) {
				break
			}
			extra[dir] = true
		}
	}
	for ref := range extra {
		if ref.IsDirectory() && a.selected.Permits(pkg.DirectoryNodeKind) {
			a.ids[ref] = identity.DirectoryKey(ref.Path).ID()
		} else if ref.IsDocument() && a.selected.Permits(pkg.DocumentNodeKind) {
			a.ids[ref] = identity.DocumentKey(ref.Path).ID()
		}
	}
	for ref, id := range a.ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ref.IsDirectory() {
			if err := a.directory(id, ref.Path); err != nil {
				return err
			}
		}
	}
	for ref, id := range a.ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		parent, ok := a.index.PhysicalParent(ref)
		if extra[ref] {
			parent, ok = ref.ParentDirectory()
		}
		if ok && a.ids[parent] != "" {
			if err := a.locate(id, a.ids[parent]); err != nil {
				return err
			}
		}
	}
	return a.publishSymlinks(ctx, extra)
}

func (a *emitter) directory(id, dir string) error {
	return a.addNode(pkg.Node{ID: id, Kind: pkg.DirectoryNodeKind, Name: path.Base(dir), Path: dir, Tags: a.opts.DirectoryTags(dir)})
}
