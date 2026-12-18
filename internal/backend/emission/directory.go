package emission

import (
	"context"
	"path"

	"github.com/compforge/codegraph/pkg"
)

type entry struct{ Path, Gitlink, Symlink string }

// +why=Path structure is independent of semantic member ownership and admission.
func (a *emitter) publishDocumentStructure(ctx context.Context, failures map[string]pkg.Diagnostic) error {
	a.stage = "directory"
	documents := map[string]entry{}
	for p, f := range a.files {
		documents[p] = entry{Path: p, Gitlink: f.Gitlink, Symlink: f.Symlink}
	}
	for p, d := range failures {
		if d.Code == "parse_error" {
			documents[p] = entry{Path: p}
		}
	}
	for p := range documents {
		docID := DocumentID(p)
		if n, ok := a.nodes[docID]; ok {
			n.Path = p
			n.Tags = a.opts.DocumentTags(p, a.files[p])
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
			id := DirectoryID(parent)
			_, exists := a.nodes[id]
			if !exists {
				if err := a.addNode(pkg.Node{ID: id, Kind: pkg.DirectoryNodeKind, Name: path.Base(parent), Path: parent, Tags: a.opts.DirectoryTags(parent)}); err != nil {
					return err
				}
			}
			if err := a.addRelation(pkg.Relation{ID: Identity(child, id, pkg.InDirectory), Source: child, Target: id, Kind: pkg.InDirectory, Confidence: pkg.Exact, Evidence: []pkg.Evidence{{Basis: "document_path", Confidence: pkg.Exact}}}); err != nil {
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
