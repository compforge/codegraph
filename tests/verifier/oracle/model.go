// Package oracle collects compiler observations independently of the graph under test.
package oracle

import (
	"fmt"

	cg "github.com/compforge/codegraph"
)

// References groups identifier bindings for scoring independently of their
// concrete read, write or type-use role in a published graph.
const References cg.RelationKind = "references"

type InputFile struct {
	Path   string `json:"path"`
	State  string `json:"state"`
	SHA256 string `json:"sha256"`
}

type Diagnostic struct {
	Project string `json:"project"`
	Code    int    `json:"code"`
	Message string `json:"message"`
	Site    *Site  `json:"site,omitempty"`
}

// The oracle records source identities, never CodeGraph-generated node IDs.
type Site struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

func (s Site) Key() string { return fmt.Sprintf("%s:%d:%d", s.Path, s.Start, s.End) }

type Declaration struct {
	ParameterProperty bool        `json:"parameterProperty,omitempty"`
	Name              string      `json:"name"`
	Kind              cg.NodeKind `json:"kind"`
	NameSite          Site        `json:"nameSite"`
	Span              Site        `json:"span"`
	Supported         bool        `json:"supported"`
	Reason            string      `json:"reason,omitempty"`
}

type Occurrence struct {
	Scope     string `json:"scope,omitempty"`
	Signature string `json:"signature,omitempty"`
	Site      Site   `json:"site"`
	Name      string `json:"name"`
	Target    string `json:"target,omitempty"`
	Class     string `json:"class"`
	Reason    string `json:"reason,omitempty"`
}

type Organization struct {
	Kind          cg.NodeKind     `json:"kind"`
	Name          string          `json:"name"`
	QualifiedName string          `json:"qualifiedName"`
	Contributions map[string]Site `json:"contributions"`
	Parent        string          `json:"parent,omitempty"`
}
type Relation struct {
	Source string          `json:"source"`
	Target string          `json:"target"`
	Kind   cg.RelationKind `json:"kind"`
	Site   Site            `json:"site"`
}

type Snapshot struct {
	Workspaces         map[string]string       `json:"workspaces,omitempty"`
	Organizations      map[string]Organization `json:"organizations,omitempty"`
	Owners             map[string]string       `json:"owners,omitempty"`
	Relations          []Relation              `json:"relations,omitempty"`
	Module             string                  `json:"module"`
	Diagnostics        []Diagnostic            `json:"diagnostics,omitempty"`
	Declarations       map[string]Declaration  `json:"declarations"`
	References         map[string]Occurrence   `json:"references"`
	Calls              map[string]Occurrence   `json:"calls"`
	Imports            map[string]Occurrence   `json:"imports"`
	ExcludedReferences map[string]Occurrence   `json:"excludedReferences"`
}

func (o *Snapshot) Boundary(from, to string) string {
	if from == to {
		return "same_document"
	}
	a, b := o.Workspaces[from], o.Workspaces[to]
	if a == "" || b == "" {
		return "cross_document"
	}
	if a != b {
		return "cross_workspace"
	}
	return "within_workspace"
}
