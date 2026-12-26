package cases_test

import (
	"bytes"
	"fmt"
	"io/fs"

	cg "github.com/compforge/codegraph"
	"github.com/pelletier/go-toml/v2"
)

type caseSpec struct {
	Description string
	Symbols     []struct {
		Name string
		Kind cg.NodeKind
	}
	Relations              []relationSpec
	Diagnostics            []string
	Documents, Directories []dependency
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

func loadCase(dir fs.FS) (caseSpec, []cg.Document, error) {
	var spec caseSpec
	data, err := fs.ReadFile(dir, "case.toml")
	if err != nil {
		return spec, nil, err
	}
	if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&spec); err != nil {
		return spec, nil, fmt.Errorf("case.toml: %w", err)
	}
	if spec.Description == "" || len(spec.Symbols)+len(spec.Relations)+len(spec.Documents)+len(spec.Directories) == 0 && spec.Diagnostics == nil {
		return spec, nil, fmt.Errorf("case.toml requires a description and at least one assertion")
	}
	var docs []cg.Document
	err = fs.WalkDir(dir, ".", func(name string, entry fs.DirEntry, err error) error {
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
	return spec, docs, err
}
