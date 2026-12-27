package ir

import (
	"testing"

	"github.com/compforge/codegraph/pkg"
)

func TestUseResolution(t *testing.T) {
	x := NewIndex(nil)
	local := UseBinding{Target: SourceRef("a", 0), Confidence: Constrained}
	u := Use{Bindings: []UseBinding{local, local}}
	u.Resolve(x, pkg.OriginUnknown, pkg.StatusUnresolved)
	if u.Origin != pkg.OriginRepository || u.Status != pkg.StatusResolved {
		t.Fatal(u)
	}
	u.Bindings = append(u.Bindings, UseBinding{Target: SourceRef("b", 0)})
	u.Resolve(x, pkg.OriginUnknown, pkg.StatusDynamic)
	g := Result{Uses: map[string][]Use{"a": {u}}}
	counts := g.ResolutionCounts()
	if len(counts) != 1 || counts[0].Status != pkg.StatusAmbiguous || counts[0].Count != 1 || counts[0].CrossDocument != 1 {
		t.Fatal(counts)
	}
}
