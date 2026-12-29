package emission

import (
	"context"
	"fmt"
	"path"

	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

type entry struct{ Path, Gitlink, Symlink string }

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

// +why=Path structure is independent of semantic member ownership and admission.
func (a *emitter) publishDocumentStructure(ctx context.Context, failures map[string]pkg.Diagnostic) error {
	if a.selected.Permits(pkg.DocumentNodeKind) {
		for _, n := range a.nodes {
			if err := ctx.Err(); err != nil {
				return err
			}
			if n.IsSymbol() {
				if err := a.locate(n.ID, a.ids[ir.DocumentRef(n.Location.Path)]); err != nil {
					return err
				}
			}
		}
	}
	a.stage = "directory"
	documents := map[string]entry{}
	for p := range a.index.Paths() {
		f := a.index.File(p)
		documents[p] = entry{Path: p, Gitlink: f.Gitlink, Symlink: f.Symlink}
	}
	for p, d := range failures {
		if d.Code == "parse_error" {
			documents[p] = entry{Path: p}
		}
	}
	for p := range documents {
		docID := identity.DocumentKey(p).ID()
		if n, ok := a.nodes[docID]; ok {
			n.Path = p
			n.Tags = a.opts.DocumentTags(p)
			if err := a.addNode(n); err != nil {
				return err
			}
		}
		if !a.selected.Permits(pkg.DirectoryNodeKind) {
			continue
		}
		child, parent := docID, path.Dir(p)
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			id := identity.DirectoryKey(parent).ID()
			_, exists := a.nodes[id]
			if !exists {
				if err := a.addNode(pkg.Node{ID: id, Kind: pkg.DirectoryNodeKind, Name: path.Base(parent), Path: parent, Tags: a.opts.DirectoryTags(parent)}); err != nil {
					return err
				}
			}
			if err := a.locate(child, id); err != nil {
				return err
			}
			if exists || parent == "." {
				break
			}
			child, parent = id, path.Dir(parent)
		}
	}
	return a.publishSymlinks(ctx, documents)
}
