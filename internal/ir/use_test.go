package ir

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// +case=Refining navigation and dispatch preserves the original syntax row.
// +link=component://docs/ir/README.md#使用位置与候选证据
func TestSiteID(t *testing.T) {
	const path = "app.ts"
	call := Use{UseSite: UseSite{Form: pkg.Calls}}
	id := call.ID(path)
	if id != (SiteID{Path: path, Kind: SiteCall}) {
		t.Fatal(id)
	}
	ref := UseSite{Form: CallTargetUse}
	if ref.ID(path) == id || ref.ID(path).Kind != SiteReference || call.ID("other.ts") == id {
		t.Fatal("site collision")
	}
	direct := ImportItemRef(path, 0, 0)
	call.Direct = &direct
	call.Bindings = []UseBinding{{Target: DeclarationRef("lib.ts", 0), Roles: RoleCall}}
	call.Resolve(NewSources(AnalysisScope{}), pkg.OriginRepository, pkg.StatusResolved)
	if call.ID(path) != id {
		t.Fatal("binding changed site identity")
	}
	call.Ordinal++
	if call.ID(path) == id {
		t.Fatal("distinct calls share an identity")
	}
}

func TestUseResolution(t *testing.T) {
	x := NewSources(AnalysisScope{})
	local := UseBinding{Target: SourceRef("a", 0), Evidence: Evidence{Confidence: Constrained}}
	u := Use{Bindings: []UseBinding{local, local}}
	u.Resolve(x, pkg.OriginUnknown, pkg.StatusUnresolved)
	if u.Origin != pkg.OriginRepository || u.Status != pkg.StatusResolved {
		t.Fatal(u)
	}
	u.Bindings = append(u.Bindings, UseBinding{Target: SourceRef("b", 0)})
	u.Resolve(x, pkg.OriginUnknown, pkg.StatusDynamic)
	g := NewGraph(AnalysisScope{}, Limits{})
	g.AddUse("a", u)
	counts := g.ResolutionCounts()
	if len(counts) != 1 || counts[0].Status != pkg.StatusAmbiguous || counts[0].Count != 1 || counts[0].CrossDocument != 1 {
		t.Fatal(counts)
	}
}

// +case=A local name can meet O1 and still need a role for O2. One
// cross-document candidate moves the whole site's requirement to O1.
// +link=component://docs/ir/README.md#使用位置完整性
func TestUseRoleGap(t *testing.T) {
	g := NewGraph(AnalysisScope{}, Limits{})
	g.Plan.DemandDriven = true
	local := UseBinding{Target: DeclarationRef("a", 0)}
	remote := UseBinding{Target: DeclarationRef("b", 0), Roles: RoleRead}
	for _, tc := range []struct {
		form     pkg.RelationKind
		bindings []UseBinding
		required graph.Level
	}{
		{NameUse, []UseBinding{local}, graph.O2},
		{NameUse, []UseBinding{local, remote}, graph.O1},
		{NameUse, []UseBinding{remote, local}, graph.O1},
		{CompositeKeyUse, []UseBinding{local}, graph.O1},
		{CallTargetUse, []UseBinding{local}, graph.O1},
	} {
		u := Use{UseSite: UseSite{Form: tc.form}, Bindings: tc.bindings}
		u.Resolve(g, pkg.OriginUnknown, pkg.StatusUnresolved)
		site := g.AddUse("a", u)
		gaps := slices.Collect(site.Gaps(graph.GapContext{Through: graph.O2}))
		want := graph.Gap{Kind: MissingRole, Required: tc.required}
		if len(gaps) != 1 || gaps[0] != want || g.Plan.NeedsRole(site) != (tc.required == graph.O1) {
			t.Fatalf("%+v: gaps %v, want %v", site, gaps, want)
		}
		if len(slices.Collect(site.Gaps(graph.GapContext{Through: graph.O0}))) != 0 {
			t.Fatal("structure analysis required a role")
		}
	}
}

// +case=Only a missing endpoint needs target resolution. A checked
// boundary has no repository proof whose role could be refined.
// +link=component://docs/ir/README.md#使用位置完整性
func TestUseWithoutRepositoryTarget(t *testing.T) {
	g := NewGraph(AnalysisScope{}, Limits{})
	for _, tc := range []struct {
		origin pkg.TargetOrigin
		status pkg.ResolutionStatus
		want   graph.GapKind
	}{
		{pkg.OriginUnknown, pkg.StatusUnresolved, MissingTarget},
		{pkg.OriginUnknown, pkg.StatusUnsupported, MissingEvidence},
		{pkg.OriginUnknown, pkg.StatusDynamic, ""},
		{pkg.OriginExternal, pkg.StatusResolved, ""},
		{pkg.OriginBuiltin, pkg.StatusResolved, ""},
	} {
		u := Use{UseSite: UseSite{Form: NameUse}}
		u.Resolve(g, tc.origin, tc.status)
		site := g.AddUse("a", u)
		gaps := slices.Collect(site.Gaps(g.Plan.gapContext()))
		if tc.want == "" {
			if len(gaps) != 0 || site.Level != graph.O2 {
				t.Fatal(site, gaps)
			}
		} else if len(gaps) != 1 || gaps[0].Kind != tc.want || site.Level != graph.O0 {
			t.Fatal(site, gaps)
		}
	}
}
