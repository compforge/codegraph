package engine

import (
	"path"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// TagSignal describes evidence about one tag on one material.
type TagSignal string

const (
	Confirm TagSignal = "confirm"
	Veto    TagSignal = "veto"
	Support TagSignal = "support"
	Oppose  TagSignal = "oppose"
)

type TagEvidence struct {
	Signal TagSignal
	Reason string
}

type TagDecision string

const (
	TagYes       TagDecision = "yes"
	TagNo        TagDecision = "no"
	TagUndecided TagDecision = "unknown"
)

// TagLookup returns the known snapshot entry kind, or the empty kind for unavailable evidence.
// Implementations must support concurrent reads. A missing path in a partial snapshot proves no negative.
type TagLookup func(string) pkg.NodeKind

// TagMaterial identifies the subject of a rule. Lookup is optional and supplied by the matcher.
type TagMaterial struct {
	Path             string
	Kind             pkg.NodeKind
	Content          []byte // Read-only document bytes, when available.
	Gitlink, Symlink string
	Lookup           TagLookup
}

// WithLookup returns an independent matcher sharing the immutable compiled rules.
func (m *TagMatcher) WithLookup(lookup TagLookup) *TagMatcher {
	copy := *m
	copy.lookup = lookup
	return &copy
}

// SnapshotTagLookup indexes supplied paths and their ancestors without retaining document bytes.
func SnapshotTagLookup(documents []Document) TagLookup {
	known := make(snapshotPaths, len(documents))
	for _, d := range documents {
		known.add(d.Path)
	}
	return known.lookup
}

type snapshotPaths map[string]pkg.NodeKind

func (known snapshotPaths) lookup(name string) pkg.NodeKind { return known[name] }

func (known snapshotPaths) add(name string) {
	known[name] = pkg.DocumentNodeKind
	for parent := path.Dir(name); known[parent] == ""; parent = path.Dir(parent) {
		known[parent] = pkg.DirectoryNodeKind
	}
}

func targetEvidence(dir TagMaterial) []TagEvidence {
	evidence := []TagEvidence{targetName}
	if dir.Lookup == nil {
		return evidence
	}
	parent := path.Dir(dir.Path)
	for _, tool := range []struct {
		manifest string
		markers  []string
	}{
		{"Cargo.toml", []string{".rustc_info.json", "debug/.fingerprint", "release/.fingerprint"}},
		{"pom.xml", []string{"classes", "maven-status"}},
	} {
		if dir.Lookup(path.Join(parent, tool.manifest)) != pkg.DocumentNodeKind {
			continue
		}
		for _, marker := range tool.markers {
			if sub := path.Dir(marker); sub != "." && dir.Lookup(path.Join(dir.Path, sub)) != pkg.DirectoryNodeKind {
				continue
			}
			kind := pkg.DirectoryNodeKind
			if marker == ".rustc_info.json" {
				kind = pkg.DocumentNodeKind
			}
			if dir.Lookup(path.Join(dir.Path, marker)) == kind {
				evidence = append(evidence, TagEvidence{Support, "output layout for " + tool.manifest})
				break
			}
		}
	}
	return evidence
}

// A manifest and its matching output layout corroborate the directory name.
// +spec=Directory names alone do not identify target build output in partial snapshots.
func resolveTarget(evidence []TagEvidence) TagDecision {
	if slices.Contains(evidence, targetName) &&
		(slices.Contains(evidence, TagEvidence{Support, "output layout for Cargo.toml"}) ||
			slices.Contains(evidence, TagEvidence{Support, "output layout for pom.xml"})) {
		return TagYes
	}
	return TagUndecided
}

var targetName = TagEvidence{Support, "directory named target"}
