package codegraph

import (
	"github.com/compforge/codegraph/internal/engine"
)

type Tag = engine.Tag

const (
	SymlinkTag       = engine.SymlinkTag
	GitlinkTag       = engine.GitlinkTag
	UnknownTag       = engine.UnknownTag
	SourceTag        = engine.SourceTag
	DocumentationTag = engine.DocumentationTag
	VersionTag       = engine.VersionTag
	ResourceTag      = engine.ResourceTag
	BinaryTag        = engine.BinaryTag
	ArchiveTag       = engine.ArchiveTag
	ToolingTag       = engine.ToolingTag
	ConfigTag        = engine.ConfigTag
	ManifestTag      = engine.ManifestTag
	LockfileTag      = engine.LockfileTag
	GeneratedTag     = engine.GeneratedTag
	TestTag          = engine.TestTag
	TestFixtureTag   = engine.TestFixtureTag
	DependencyTag    = engine.DependencyTag
	BuildOutputTag   = engine.BuildOutputTag
	CacheTag         = engine.CacheTag
	MinifiedTag      = engine.MinifiedTag
)

// TagRule assigns Name to each Document or Directory whose snapshot-relative
// slash-separated path matches Pattern. Directory paths have no trailing slash;
// the root is ".". Patterns use Go regular expressions (unanchored unless specified).
// Languages optionally restricts matches to adapter names recognized from the path;
// an empty list adds no language restriction. It never loads parsers or source bytes.
type TagRule = engine.TagRule

// BuiltinTagRules returns a fresh rule set for common repository material.
// Callers may append custom rules or supply a replacement through Options.TagRules.
// Tags describe path conventions; consumers decide whether to exclude material.
func BuiltinTagRules() []TagRule {
	return engine.BuiltinTagRules()
}

// TagMatcher applies compiled path rules without reading files or constructing a graph.
// It is immutable after construction and safe for concurrent Match calls.
// The zero value has no path rules; DocumentTags still classifies formats.
type TagMatcher = engine.TagMatcher

// NewTagMatcher validates and compiles rules. Nil selects BuiltinTagRules;
// an explicit empty slice disables path tags. Later changes to rules do not affect
// the matcher. Invalid regular expressions and blank names return an error.
func NewTagMatcher(rules []TagRule) (*TagMatcher, error) {
	return engine.NewTagMatcher(rules)
}

// TagSignal describes evidence about one tag on one material.
type TagSignal = engine.TagSignal

const (
	Confirm = engine.Confirm
	Veto    = engine.Veto
	Support = engine.Support
	Oppose  = engine.Oppose
)

type TagEvidence = engine.TagEvidence

type TagDecision = engine.TagDecision

const (
	TagYes       = engine.TagYes
	TagNo        = engine.TagNo
	TagUndecided = engine.TagUndecided
)

// TagLookup returns the known snapshot entry kind, or the empty kind for unavailable evidence.
// Implementations must support concurrent reads. A missing path in a partial snapshot proves no negative.
type TagLookup = engine.TagLookup

// TagMaterial identifies the subject of a rule. Lookup is optional and supplied by the matcher.
type TagMaterial = engine.TagMaterial

// SnapshotTagLookup indexes supplied paths and their ancestors without retaining document bytes.
func SnapshotTagLookup(documents []Document) TagLookup {
	return engine.SnapshotTagLookup(documents)
}
