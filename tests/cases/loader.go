// Package cases discovers the same fixture IDs and source inputs for local
// graph assertions and independent compiler checks.
package cases

import (
	"bytes"
	"fmt"
	"io/fs"
	"strings"

	cg "github.com/compforge/codegraph"
	"github.com/pelletier/go-toml/v2"
)

type Case struct {
	ID          string `toml:"-"`
	Oracle      *Oracle
	Description string
	Symbols     []struct {
		Name string
		Kind cg.NodeKind
	}
	Prefix *struct {
		Documents []string
		Relations []relationSpec
	}
	Callees                []calleeSpec
	Callers                []callerSpec
	Relations              []relationSpec
	Diagnostics            []string
	Missed, Analysis       []string
	Documents, Directories []dependency
}

// Oracle pins the independent reference population. Expected targets come
// from compiler or reviewed answers, never from the graph assertions.
type Oracle struct {
	Calls           *int
	References      *int
	PropertyTargets *int
	SymbolPairs     *int
	CheckShadowing  bool
}

type callerSpec struct {
	MissedCalls                                       *int
	Target                                            string
	Reads, Documents, DeferredImports, MissingImports []string
}

type calleeSpec struct {
	MissedCalls                                              *int
	Source                                                   string
	ExtraRoots, Reads, DeferredImports, MissingImports, Gaps []string
}

type relationSpec struct {
	Source, Expression string
	Kind               cg.RelationKind
	Targets            []string
	Basis              string
	Confidence         cg.Confidence
}

type dependency struct {
	Source, Target string
	Absent         bool
}

// Select matches complete path segments under <language>/<feature>/<case>.
func Select(root fs.FS, language, prefix string) ([]Case, error) {
	ids, err := fs.Glob(root, "*/*/*")
	if err != nil {
		return nil, err
	}
	prefix = strings.TrimSuffix(prefix, "/")
	var selected []Case
	for _, id := range ids {
		if language != "" && !strings.HasPrefix(id, language+"/") {
			continue
		}
		if prefix != "" && id != prefix && !strings.HasPrefix(id, prefix+"/") {
			continue
		}
		name := id + "/case.toml"
		data, err := fs.ReadFile(root, name)
		if err != nil {
			return nil, err
		}
		c := Case{ID: id}
		if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&c); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if c.Description == "" || len(c.Symbols)+len(c.Relations)+len(c.Documents)+len(c.Directories) == 0 && c.Diagnostics == nil && c.Missed == nil && c.Analysis == nil {
			return nil, fmt.Errorf("%s requires a description and at least one assertion", name)
		}
		if p := c.Prefix; p != nil && (len(p.Documents) == 0 || len(p.Relations) == 0) {
			return nil, fmt.Errorf("%s: prefix requires documents and relations", name)
		}
		if o := c.Oracle; o != nil {
			if o.Calls == nil || *o.Calls < 0 {
				return nil, fmt.Errorf("%s: oracle requires a non-negative calls count", name)
			}
			if o.References != nil && *o.References < 0 {
				return nil, fmt.Errorf("%s: invalid oracle references", name)
			}
			if o.SymbolPairs != nil && *o.SymbolPairs < 0 {
				return nil, fmt.Errorf("%s: invalid oracle symbolPairs", name)
			}
			if o.PropertyTargets != nil && *o.PropertyTargets < 0 {
				return nil, fmt.Errorf("%s: invalid oracle propertyTargets", name)
			}
		}
		selected = append(selected, c)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no matching cases for language=%q case=%q", language, prefix)
	}
	return selected, nil
}

// LoadDocuments excludes the verifier's answers from both analysis inputs.
// +link=component://docs/verifier/cases.md#固定语义场景
func (c Case) LoadDocuments(root fs.FS) ([]cg.Document, error) {
	dir, err := fs.Sub(root, c.ID)
	if err != nil {
		return nil, err
	}
	var docs []cg.Document
	err = fs.WalkDir(dir, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && name == "oracle" && entry.IsDir() && c.Oracle != nil {
			return fs.SkipDir
		}
		if err != nil || entry.IsDir() || name == "case.toml" {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("expected a regular file: %s", name)
		}
		content, err := fs.ReadFile(dir, name)
		if err != nil {
			return err
		}
		docs = append(docs, cg.Document{Path: name, Content: content})
		return nil
	})
	if err == nil && len(docs) == 0 {
		err = fmt.Errorf("case has no input documents")
	}
	return docs, err
}
