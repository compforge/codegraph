package flow

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=IR alone can explain dispatch. Change only the receiver or its
// parameter and the same checked method sets produce different targets.
// +link=component://docs/compiler/analysis.md#接口实参分派
func TestDispatchInterfaces(t *testing.T) {
	const path = "consumer"
	contract := ir.DeclarationRef("api", 0)
	unrelated := ir.DeclarationRef("api", 1)
	direct := ir.UseBinding{Target: contract, Confidence: ir.Constrained, Roles: ir.RoleCall}
	left := ir.ParameterOrigin{Path: path, Offset: 10}
	right := ir.ParameterOrigin{Path: path, Offset: 20}
	argument := func(method int, instance ir.DispatchTypeID, param ir.ParameterOrigin) ir.InterfaceArgument {
		arg := ir.InterfaceArgument{
			ArgumentBinding:   ir.ArgumentBinding{Site: ir.SourceLocation{Path: "setup", Span: ir.Span{Start: method, End: method + 1}}},
			ParameterInstance: instance, ParameterOrigin: param,
			Methods: []ir.MethodImplementation{{Requirement: contract, Implementation: ir.DeclarationRef("impl", method)}},
		}
		if param.Path != "" {
			arg.OpenParameterType = 3
		}
		return arg
	}
	a, b := argument(0, 1, left), argument(1, 1, right)
	c := argument(2, 2, ir.ParameterOrigin{})
	testArg := argument(3, 1, right)
	testArg.TestOnly = true
	testMethod := argument(4, 1, right)
	testMethod.Methods[0].TestOnly = true
	duplicate := b
	duplicate.Site.Path = "later"
	wrong := argument(5, 1, right)
	wrong.Methods[0].Requirement = unrelated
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
			g := &ir.Graph{
				Calls: map[string][]ir.CallSite{path: {{Ordinal: 1, Targets: []ir.UseBinding{direct}}}},
				InterfaceDispatch: ir.InterfaceDispatch{
					Calls: map[string][]ir.InterfaceCall{path: {{InTest: tc.test, Receivers: tc.receivers}}},
				},
			}
			for _, arg := range []ir.InterfaceArgument{a, b, c, testArg, testMethod, duplicate, wrong, argument(6, 0, ir.ParameterOrigin{})} {
				if err := g.InterfaceDispatch.AddArgument(t.Context(), arg, 10); err != nil {
					t.Fatal(err)
				}
			}
			if err := DispatchInterfaces(t.Context(), g, []string{path}, 10); err != nil {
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
	arg := ir.InterfaceArgument{ParameterInstance: 1, Methods: []ir.MethodImplementation{{Requirement: contract, Implementation: ir.DeclarationRef("impl", 0)}}}
	build := func() *ir.Graph {
		call := ir.CallSite{Targets: []ir.UseBinding{{Target: contract}}}
		receiver := []ir.InterfaceReceiver{{Instance: 1}}
		g := &ir.Graph{
			Calls: map[string][]ir.CallSite{"use": {call, call}},
			InterfaceDispatch: ir.InterfaceDispatch{
				Calls: map[string][]ir.InterfaceCall{"use": {{Receivers: receiver}, {CallIndex: 1, Receivers: receiver}}}},
		}
		for range 2 {
			if err := g.InterfaceDispatch.AddArgument(t.Context(), arg, 1); err != nil {
				t.Fatal(err)
			}
		}
		return g
	}
	paths := []string{"use"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := DispatchInterfaces(ctx, build(), paths, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := DispatchInterfaces(t.Context(), build(), paths, 0); !errors.Is(err, ir.ErrEdgeLimit) {
		t.Fatal(err)
	}
	if err := DispatchInterfaces(t.Context(), build(), paths, 1); !errors.Is(err, ir.ErrEvidenceLimit) {
		t.Fatal(err)
	}
	if err := DispatchInterfaces(t.Context(), build(), paths, 2); err != nil {
		t.Fatal(err)
	}
}
