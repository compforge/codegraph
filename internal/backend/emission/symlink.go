package emission

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// publishSymlinks records immediate entry references, not a dereferenced view.
// +spec=Link chains and cycles preserve entry identity; missing targets never create nodes.
// +why=Filesystem discovery and dereference policy belong to the snapshot consumer.
// +link=component://docs/document.md
func (a *emitter) publishSymlinks(ctx context.Context, extra map[ir.Ref]bool) error {
	known := func(ref ir.Ref) bool { return extra[ref] || a.index.HasNode(ref) }
	a.stage = "symlink"
	for name := range a.index.Paths() {
		doc := a.index.File(name)
		if err := ctx.Err(); err != nil {
			return err
		}
		if doc.Symlink == "" {
			continue
		}
		target, reason := a.symlinkTarget(doc, known)
		if reason != "" {
			a.diagnostics = append(a.diagnostics, pkg.Diagnostic{Code: "unresolved_symlink", Subject: pkg.RelationsSubject, Relation: pkg.LinksTo,
				Location: pkg.Location{Path: name}, Message: "symlink target " + doc.Symlink + ": " + reason})
			continue
		}
		targetID := identity.DirectoryKey(target).ID()
		if known(ir.DocumentRef(target)) {
			targetID = identity.DocumentKey(target).ID()
		}
		if err := a.addRelation(pkg.Relation{Source: identity.DocumentKey(name).ID(), Target: targetID, Kind: pkg.LinksTo, Confidence: pkg.Exact,
			Evidence: a.singleProof("symlink_target", pkg.Exact)}); err != nil {
			return err
		}
	}
	return nil
}

// symlinkTarget walks known directory entries before interpreting '..'. Cleaning
// the target first would incorrectly resolve paths through missing entries or links.
func (a *emitter) symlinkTarget(doc ir.SourceFile, known func(ir.Ref) bool) (string, string) {
	if path.IsAbs(doc.Symlink) {
		return "", "absolute target is outside snapshot-relative resolution"
	}
	current := path.Dir(doc.Path)
	for _, part := range strings.Split(doc.Symlink, "/") {
		if current != "." && known(ir.DocumentRef(current)) {
			entry := a.index.File(current)
			if entry.Symlink != "" {
				return "", "target traverses a symlink entry: " + current
			}
			if entry.Gitlink != "" {
				return "", "target traverses an opaque gitlink: " + current
			}
			return "", "target traverses a file entry: " + current
		}
		if !known(ir.DirectoryRef(current)) {
			return "", "directory is not supplied: " + current
		}
		switch part {
		case "", ".":
		case "..":
			if current == "." {
				return "", "target escapes the snapshot"
			}
			current = path.Dir(current)
		default:
			current = path.Join(current, part)
		}
	}
	if known(ir.DocumentRef(current)) {
		return current, ""
	}
	if known(ir.DirectoryRef(current)) {
		return current, ""
	}
	return "", "target entry is not supplied: " + current
}
