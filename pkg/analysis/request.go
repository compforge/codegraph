// Package analysis defines the inputs and coverage of a snapshot analysis.
// CodeGraph sessions execute requests and publish immutable graphs.
// +link=component://docs/analysis.md
package analysis

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/compforge/codegraph/pkg"
)

// Snapshot describes one repository revision available to a session.
// Document paths and component roots are relative to the repository root.
// Component ownership and language context are available before any reads.
type Snapshot struct {
	ID         string
	Documents  []string
	Components []pkg.Component
}

// Scope restricts the repository snapshot. Entries within a field are
// alternatives. Nonempty fields intersect. The zero value allows the whole
// snapshot, subject to the session's fixed limits.
type Scope struct {
	// Components selects owners by their exact root. The deepest owner wins.
	Components []string
	// Directories selects physical subtrees, including nested components.
	Directories []string
	// Documents selects exact paths.
	Documents []string
}

// Request selects coverage, starting points and semantic depth independently.
type Request struct {
	Scope Scope
	// Roots are visited in first occurrence order. A call goal requires a
	// symbol first and accepts additional documents or components as context.
	Roots []Root
	Goal  Goal
	// Level defaults to the session level.
	Level Level
	// InitialBatchSize defaults to one. Later batches grow geometrically.
	// All chooses the growth factor from the in-scope document count.
	// RootsOnly and All may absorb a small final batch.
	InitialBatchSize int
}

type rootKind uint8

const (
	documentRoot rootKind = iota
	componentRoot
	symbolRoot
)

// Root identifies a component's entry documents, a document, or a declaration.
type Root struct {
	kind   rootKind
	path   string
	offset int
}

// ComponentRoot selects the named component's declared entry documents.
// Use "." for a repository-root component. Scope independently bounds discovery.
// +link=component://docs/analysis.md#组件入口
func ComponentRoot(path string) Root { return Root{kind: componentRoot, path: path} }

// DocumentRoot starts analysis at a snapshot-relative document.
func DocumentRoot(path string) Root { return Root{kind: documentRoot, path: path} }

// SymbolRoot selects a declaration by a zero-based UTF-8 byte offset in its name.
func SymbolRoot(path string, offset int) Root {
	return Root{kind: symbolRoot, path: path, offset: offset}
}

// Path returns the component root directory or the selected document path.
func (r Root) Path() string      { return r.path }
func (r Root) IsComponent() bool { return r.kind == componentRoot }
func (r Root) IsSymbol() bool    { return r.kind == symbolRoot }

// Offset is meaningful only for a symbol root. Zero is a valid offset.
func (r Root) Offset() int { return r.offset }

// Validate checks the request independently of a snapshot. The session
// applies the inherited level and validates scope membership before reading.
// +spec=Only call goals select a symbol. They require binding at O1 or O2.
// +link=component://docs/analysis.md#选择分析目标
func (r Request) Validate() error {
	if r.InitialBatchSize < 0 {
		return errors.New("initial batch size must not be negative")
	}
	if r.Level != "" {
		if err := r.Level.Validate(); err != nil {
			return err
		}
	}
	roots := r.Roots
	switch r.Goal {
	case All:
	case RootsOnly, Dependencies:
		if len(roots) == 0 {
			return errors.New("graph analysis requires document or component roots")
		}
	case Callers, Callees:
		if r.Level == O0 {
			return errors.New("call query requires O1 or O2")
		}
		if len(roots) == 0 || !roots[0].IsSymbol() {
			return errors.New("call query requires a symbol as the first root")
		}
		if roots[0].offset < 0 {
			return errors.New("symbol offset must be nonnegative")
		}
	default:
		return fmt.Errorf("unknown analysis goal %d", r.Goal)
	}
	for i, root := range roots {
		if !fs.ValidPath(root.path) || root.path == "." && !root.IsComponent() {
			return fmt.Errorf("invalid root path %q", root.path)
		}
		if root.IsSymbol() && (i != 0 || r.Goal != Callers && r.Goal != Callees) {
			return fmt.Errorf("unexpected symbol root %q", root.path)
		}
	}
	return nil
}
