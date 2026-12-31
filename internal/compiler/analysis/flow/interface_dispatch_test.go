package flow

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=IR alone can explain dispatch. Change only the receiver or its
// parameter and the same checked method sets produce different targets.
// +link=component://docs/compiler/analysis.md#接口实参分派
func TestDispatchInterfaces(t *testing.T) {
	const path = "consumer"
	contract := ir.DeclarationRef("api", 0)
	unrelated := ir.DeclarationRef("api", 1)
	direct := ir.UseBinding{Target: contract, Roles: ir.RoleCall, Evidence: ir.Evidence{Confidence: ir.Constrained}}
	left := ir.ParameterOrigin{Path: path, Offset: 10}
	right := ir.ParameterOrigin{Path: path, Offset: 20}
	for _, tc := range []struct {
		name      string
		test      bool
		receivers []ir.InterfaceReceiver
		want      []int
	}{
		{"closed", false, []ir.InterfaceReceiver{{Instance: 1}}, []int{0, 1}},
		{"different instance", false, []ir.InterfaceReceiver{{Instance: 2}}, []int{2}},
		{"stable parameter", false, []ir.InterfaceReceiver{{Instance: 3, ParameterOrigin: right}}, []int{1}},
		{"lost alias", false, []ir.InterfaceReceiver{{Instance: 3}}, nil},
		{"two selectors", false, []ir.InterfaceReceiver{{Instance: 3, ParameterOrigin: left}, {Instance: 1}}, []int{0, 1}},
		{"unknown", false, []ir.InterfaceReceiver{{}}, nil},
		{"test", true, []ir.InterfaceReceiver{{Instance: 1}}, []int{0, 1, 3, 4}},
		{"test imports production", true, []ir.InterfaceReceiver{{ProductionInstance: 1}}, []int{0, 1}},
		{"production has no projection", false, []ir.InterfaceReceiver{{ProductionInstance: 1}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newDispatchGraph()
			addCheckedCall(g, path, ir.CheckedApplication{InTest: tc.test, Receivers: tc.receivers}, direct)
			inject := func(method int, instance ir.DispatchTypeID, param ir.ParameterOrigin, testArg, testMethod bool, requirement ir.Ref) {
				in := &g.Resolution.Inputs.Checked
				slot := ir.InterfaceSlot{ParameterInstance: instance, ParameterOrigin: param, MethodSet: len(in.MethodSets)}
				if param.Path != "" {
					slot.OpenParameterType = 3
				}
				in.MethodSets = append(in.MethodSets, []ir.MethodImplementation{{Requirement: requirement, Implementation: ir.DeclarationRef("impl", method), TestOnly: testMethod}})
				addCheckedCall(g, "setup", ir.CheckedApplication{InTest: testArg, Slots: []ir.InterfaceSlot{slot}}, packageCall)
			}
			inject(0, 1, left, false, false, contract)
			inject(1, 1, right, false, false, contract)
			inject(2, 2, ir.ParameterOrigin{}, false, false, contract)
			inject(3, 1, right, true, false, contract)
			inject(4, 1, right, false, true, contract)
			inject(5, 1, right, false, false, unrelated)
			inject(6, 0, ir.ParameterOrigin{}, false, false, contract)
			inject(1, 1, right, false, false, contract)
			if err := DispatchInterfaces(t.Context(), g, []string{path, "setup"}, 10); err != nil {
				t.Fatal(err)
			}
			proofs := g.Calls[path][0].Targets
			if proofs[0] != direct || g.Remaining(10) != 10-len(tc.want) {
				t.Fatal(proofs)
			}
			var got []int
			for _, p := range proofs[1:] {
				if p.Roles != ir.RoleCall || p.Confidence != ir.Speculative || p.Basis != "interface_argument" || p.Location == nil || p.Location.Path != "setup" || p.Location.Start != p.Target.Declaration {
					t.Fatal(p)
				}
				got = append(got, p.Target.Declaration)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// +case=Repeated injections share a candidate, but each successful call
// binding spends evidence. Candidate overflow and cancellation stop dispatch.
// +link=component://docs/compiler/analysis.md#接口实参分派
func TestInterfaceDispatchLimits(t *testing.T) {
	contract := ir.DeclarationRef("api", 0)
	build := func() *ir.Graph {
		g := newDispatchGraph()
		for range 2 {
			addCheckedCall(g, "setup", ir.CheckedApplication{Slots: []ir.InterfaceSlot{{ParameterInstance: 1}}}, packageCall)
			addCheckedCall(g, "use", ir.CheckedApplication{Receivers: []ir.InterfaceReceiver{{Instance: 1}}}, ir.UseBinding{Target: contract})
		}
		return g
	}
	paths := []string{"setup", "use"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := DispatchInterfaces(ctx, build(), paths, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	overflow := build()
	overflow.Resolution.Inputs.Checked.MethodSets[0] = append(overflow.Resolution.Inputs.Checked.MethodSets[0],
		ir.MethodImplementation{Requirement: contract, Implementation: ir.DeclarationRef("impl", 1)})
	if err := DispatchInterfaces(t.Context(), overflow, paths, 1); !errors.Is(err, ir.ErrEdgeLimit) {
		t.Fatal(err)
	}
	if got := overflow.Calls["use"][0].Targets; len(got) != 1 || got[0].Target != contract || overflow.ProofCount() != 0 {
		t.Fatalf("partial dispatch after candidate overflow: %v", got)
	}
	if err := DispatchInterfaces(t.Context(), build(), paths, 1); !errors.Is(err, ir.ErrEvidenceLimit) {
		t.Fatal(err)
	}
	if err := DispatchInterfaces(t.Context(), build(), paths, 2); err != nil {
		t.Fatal(err)
	}
}

var packageCall = ir.UseBinding{Target: ir.DeclarationRef("api", 1), Evidence: ir.Evidence{Basis: "package_function", Confidence: ir.Exact}}

func newDispatchGraph() *ir.Graph {
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{}), ir.Limits{})
	g.Resolution.Inputs.Checked.Applications = make(map[ir.SourceLocation]ir.CheckedApplication)
	g.Resolution.Inputs.Checked.MethodSets = [][]ir.MethodImplementation{{{Requirement: ir.DeclarationRef("api", 0), Implementation: ir.DeclarationRef("impl", 0)}}}
	return g
}

func addCheckedCall(g *ir.Graph, path string, app ir.CheckedApplication, targets ...ir.UseBinding) {
	f := g.Scope.Files[path]
	f.Path = path
	i := len(f.Calls)
	at := ir.SourceLocation{Path: path, Span: ir.Span{Start: i, End: i + 1}}
	f.Calls = append(f.Calls, ir.Call{Span: at.Span})
	g.Scope.Files[path] = f
	g.Calls[path] = append(g.Calls[path], ir.CallSite{Ordinal: i, Targets: targets})
	g.Resolution.Inputs.Checked.Applications[at] = app
}

// +case=Repeated injections each need a slot even when they share a
// candidate. Only the current, unambiguous function target can supply it.
// +link=component://docs/compiler/analysis.md#接口实参分派
func TestInterfaceSlotAllowance(t *testing.T) {
	g := newDispatchGraph()
	paths := []string{"setup"}
	contract := ir.DeclarationRef("api", 0)
	app := ir.CheckedApplication{Slots: []ir.InterfaceSlot{{ParameterInstance: 1}}}
	addCheckedCall(g, "setup", app, packageCall, packageCall)
	addCheckedCall(g, "setup", app, ir.UseBinding{Target: contract, Evidence: ir.Evidence{Basis: "receiver_type"}})
	rejected := app
	rejected.Rejected = true
	addCheckedCall(g, "setup", rejected, packageCall)
	addCheckedCall(g, "setup", app, packageCall)
	addCheckedCall(g, "setup", app, packageCall)
	if err := BindArguments(t.Context(), g, paths, 1); !errors.Is(err, ir.ErrEdgeLimit) {
		t.Fatal(err)
	}
	if err := BindArguments(t.Context(), g, paths, 2); err != nil {
		t.Fatal(err)
	}
	index, err := interfaceCandidates(t.Context(), g, paths, 1)
	if err != nil || len(index[contract]) != 1 || index[contract][0].injection.Start != 3 {
		t.Fatal(index, err)
	}
	g.Calls["setup"][3].Targets = nil
	index, err = interfaceCandidates(t.Context(), g, paths, 1)
	if err != nil || len(index[contract]) != 1 || index[contract][0].injection.Start != 4 {
		t.Fatal(index, err)
	}
}
