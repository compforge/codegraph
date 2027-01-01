package ir

import (
	"bytes"
	"encoding/gob"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Two uses at one byte range retain distinct diagnostics. A synthetic
// identity can carry a path even when it has no declaration ordinal.
// +link=component://docs/ir/README.md#跨进程复用
func TestArtifactIdentity(t *testing.T) {
	const path = "types.ts"
	g := mergedGraph(t)
	prop := g.LiteralProperty(PropertySite{SourceLocation: SourceLocation{Path: path}}, "id")
	g.Bindings = []ReferenceBinding{{Path: path, Targets: []BindingTarget{{DeclarationRef(path, 0), Constrained}, {prop, Speculative}}}}
	g.Uses[path][0].Direct = &prop
	f := g.Files[path]
	for owner, code := range []string{"missing", "unsupported"} {
		u := Use{UseSite: UseSite{Form: pkg.Calls, Ordinal: len(f.Calls), Owner: owner}}
		u.Resolve(g, pkg.OriginUnknown, pkg.StatusUnresolved)
		f.Calls = append(f.Calls, Call{Name: code})
		g.RecordUseFinding(&u, Finding{Path: path, Code: code})
		g.AddUse(path, u)
	}
	g.Files[path] = f
	want, err := g.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := want.Encode(t.Context(), gob.NewEncoder(&buf)); err != nil {
		t.Fatal(err)
	}
	got, err := DecodeView(t.Context(), gob.NewDecoder(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasNode(prop) || !reflect.DeepEqual(slices.Collect(got.Bindings()), g.Bindings) {
		t.Fatalf("bindings after decode: %+v", got.bindings)
	}
	for i := range g.Uses[path] {
		use, finding := got.Use(path, i)
		original, originalFinding := want.Use(path, i)
		if finding != nil && finding.Owner != DeclarationRef(path, use.Owner) {
			t.Fatalf("use %d lost owner: %+v", i, finding)
		}
		if !reflect.DeepEqual(use, original) || !reflect.DeepEqual(finding, originalFinding) {
			t.Fatalf("use %d: %+v, %+v", i, use, finding)
		}
	}
}

func TestArtifactInvalidReferences(t *testing.T) {
	for name, damage := range map[string]func(*graphRecord){
		"path":          func(d *graphRecord) { d.Files[0].Path = "/bad" },
		"use level":     func(d *graphRecord) { d.Files[0].Uses[0].Level = "O3" },
		"use boundary":  func(d *graphRecord) { d.Files[0].Uses[0].CrossDocument = true },
		"summary owner": func(d *graphRecord) { d.Nodes[0].Summary = &FunctionSummary{} },
		"return span": func(d *graphRecord) {
			for j, n := range d.Nodes {
				if n.Ref.IsDeclaration() {
					d.Nodes[j].Callable = true
					d.Nodes[j].Summary = &FunctionSummary{Returns: []Span{{End: 1}}}
					return
				}
			}
		},
		"node level":    func(d *graphRecord) { d.Nodes[0].Level = "O3" },
		"edge level":    func(d *graphRecord) { d.Edges[0].Level = "O3" },
		"module status": func(d *graphRecord) { d.Files[0].Imports = []ModuleResolution{{Status: 99}} },
		"import site":   func(d *graphRecord) { d.Nodes[0].Binding = &ModuleBinding{Site: ImportSite{Import: 1}} },
		"local export state": func(d *graphRecord) {
			d.Nodes[0].NodeKind = pkg.Export
			d.Nodes[0].Binding = &ModuleBinding{Site: ImportSite{Import: -1}, LocalState: 99}
		},
		"duplicate": func(d *graphRecord) { d.Nodes = append(d.Nodes, d.Nodes[0]) },
		"alias": func(d *graphRecord) {
			d.Nodes[0].NodeKind = pkg.TypeAlias
			d.Nodes[0].Alias = &AliasBinding{Resolution: pkg.Resolution{Origin: pkg.OriginRepository, Status: pkg.StatusResolved}, Edge: len(d.Edges)}
		},
		"group":  func(d *graphRecord) { d.Files[0].DeclarationGroups[0][0] = -1 },
		"parent": func(d *graphRecord) { d.Files[0].Declarations[0].Parent = 10 },
		"cycle": func(d *graphRecord) {
			d.Files[0].Declarations[0].Parent = 1
			d.Files[0].Declarations[1].Parent = 0
		},
		"mixed resource roles": func(d *graphRecord) {
			f := &d.Files[0]
			f.ResourceReferences = []ResourceReference{{Owner: -1, Path: f.Path}}
			f.Uses[0].Form = pkg.UsesResource
			f.Uses[0].Bindings = []UseBinding{{Target: DocumentRef(f.Path), Roles: RoleResource | RoleRead, Evidence: Evidence{Confidence: Exact}}}
		},
		"role":            func(d *graphRecord) { d.Files[0].Uses[0].Bindings[0].Roles = RoleResource },
		"duplicate proof": func(d *graphRecord) { d.Edges[0].Evidence = append(d.Edges[0].Evidence, d.Edges[0].Evidence[0]) },
		"syntax":          func(d *graphRecord) { d.Files[0].References[0].Span.End = 1 },
		"finding":         func(d *graphRecord) { d.Files[0].Uses[0].FindingID = 1 },
		"finding owner": func(d *graphRecord) {
			f := &d.Files[0]
			f.Uses[0].FindingID = 1
			d.RecordedFindings = []Finding{{Path: f.Path, Owner: DeclarationRef(f.Path, len(f.Declarations))}}
		},
		"target":  func(d *graphRecord) { d.Edges[0].Target = Ref{} },
		"proof":   func(d *graphRecord) { d.Edges[0].Evidence[0].Location = &SourceLocation{Path: "missing"} },
		"ordinal": func(d *graphRecord) { d.Files[0].Occurrences[0].Ordinal = -1 },
		"edge":    func(d *graphRecord) { d.Files[0].Occurrences[0].Edges = []int{len(d.Edges)} },
		"direct":  func(d *graphRecord) { d.Files[0].Occurrences[0].Direct = &Ref{} },
	} {
		t.Run(name, func(t *testing.T) {
			g := mergedGraph(t)
			g.Occurrences = make(map[string][]Occurrence)
			g.Occurrences["types.ts"] = []Occurrence{{UseSite: g.Uses["types.ts"][0].UseSite, Kind: pkg.UsesType}}
			var buf bytes.Buffer
			v, err := g.View(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := v.Encode(t.Context(), gob.NewEncoder(&buf)); err != nil {
				t.Fatal(err)
			}
			var d graphRecord
			if err := gob.NewDecoder(&buf).Decode(&d); err != nil {
				t.Fatal(err)
			}
			if _, err := d.restore(t.Context()); err != nil {
				t.Fatal(err)
			}
			damage(&d)
			if _, err := d.restore(t.Context()); err == nil {
				t.Fatalf("accepted invalid %s", name)
			}
		})
	}
}

// +case=Restoring the edge index preserves ordinals and charges only additional proofs.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestCheckpointIndex(t *testing.T) {
	g := mergedGraph(t)
	site := g.Uses["types.ts"][0].UseSite
	g.Uses = nil
	g.DiscoveryFor("types.ts")
	g.Resolution.Inputs.Plans = []CallPlan{{Name: "fixture", Paths: g.Scope.Names}}
	last := len(g.Edges) - 1
	key := g.Edges[last].Key()
	proof := Evidence{Basis: "additional", Confidence: g.Edges[last].Confidence}
	g.AddEvidence(key, proof)
	limits := Limits{Entities: len(g.Nodes), Relations: len(g.Edges), Evidence: g.EvidenceCount}
	decode := func() (*Graph, error) {
		t.Helper()
		var buf bytes.Buffer
		if err := g.EncodeCheckpoint(t.Context(), gob.NewEncoder(&buf)); err != nil {
			return nil, err
		}
		return DecodeCheckpoint(t.Context(), gob.NewDecoder(&buf), AnalysisPlan{DemandDriven: true}, limits)
	}
	got, err := decode()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Plan.DemandDriven || !slices.Equal(got.Scope.Names, g.Scope.Names) || got.Occurrences != nil || !reflect.DeepEqual(got.Edges, g.Edges) {
		t.Fatal("restored graph lost plan, order or stage")
	}
	got.AddEvidence(key, proof)
	if id, ok := got.EdgeID(key); !ok || id != last || got.Err() != nil || got.EvidenceCount != g.EvidenceCount {
		t.Fatal("old edge or proof charged twice")
	}
	proof.Basis = "new"
	got.AddEvidence(key, proof)
	if !errors.Is(got.Err(), ErrEvidenceLimit) {
		t.Fatal(got.Err())
	}
	g.Occurrences = map[string][]Occurrence{"types.ts": {{UseSite: site, Kind: pkg.UsesType}}}
	if _, err := decode(); err == nil {
		t.Fatal("accepted finalized navigation")
	}
	g.Occurrences = nil
	limits.Relations++
	limits.Evidence += len(g.Edges[0].Evidence)
	g.Edges = append(g.Edges, g.Edges[0])
	if _, err := decode(); err == nil {
		t.Fatal("accepted duplicate edge")
	}
}
