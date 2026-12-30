package engine

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/frontend/ecmascript"
	"github.com/compforge/codegraph/pkg"
)

// +case=The same cached syntax can be rebound after adding or removing
// declaration evidence. An explicit repository mapping wins over a package.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationEnvironmentRebuild(t *testing.T) {
	e := newTestExtractor(t, nil)
	app := extractTestFacts(t, e, "app.ts", `import {make} from "tools"
 export function run(){ make().text().trim(); runtime.label.trim() }`)
	local := extractTestFacts(t, e, "local.ts", `class Tool { text():string { return "" } }
 export function make():Tool { return new Tool() }`)
	model := &pkg.TypeScriptDeclarations{
		Globals: map[string]pkg.DeclarationBinding{"runtime": {Value: "host"}},
		Modules: map[string]map[string]pkg.DeclarationBinding{"tools": {"make": {Value: "?", Call: "tool"}}},
		Types:   map[string]pkg.DeclarationMembers{"host": {Properties: map[string]string{"label": "string"}}, "tool": {Methods: map[string]string{"text": "string"}}},
	}
	rc := Options{Components: []pkg.Component{{Root: ".", TypeScriptDeclarations: model}}}
	if _, err := NewBatch("small", Options{Components: rc.Components, Resources: ResourcePolicy{MaxEvidence: 3}}); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	b, err := NewBatch("app", rc)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Add(app, local); err != nil {
		t.Fatal(err)
	}
	delete(model.Globals, "runtime")
	delete(model.Modules["tools"], "make")
	delete(model.Types["host"].Properties, "label")
	delete(model.Types["tool"].Methods, "text")
	first, report, err := b.Analyze(t.Context())
	if err != nil || len(report.Gaps()) != 0 {
		t.Fatalf("%v %+v", err, report.Gaps())
	}
	frozen := b.resolution.Components["."].TypeScriptDeclarations
	if err := b.SetInputs([]pkg.Component{{Root: ".", TypeScriptDeclarations: &pkg.TypeScriptDeclarations{Globals: map[string]pkg.DeclarationBinding{"runtime": {Value: "absent"}}}}}, nil); err == nil {
		t.Fatal("bad reference accepted")
	}
	if b.Result() != first || b.resolution.Components["."].TypeScriptDeclarations != frozen {
		t.Fatal("failed update replaced previous state")
	}
	mapped := Options{Components: []pkg.Component{{Root: ".", TypeScriptDeclarations: frozen}}, Imports: []ImportResolution{{Document: "app.ts", Import: app.Imports[0], Targets: []string{"local.ts"}, Confidence: pkg.Exact}}}
	if err := b.SetInputs(mapped.Components, mapped.Imports); err != nil {
		t.Fatal(err)
	}
	g, report, err := b.Analyze(t.Context())
	if err != nil || len(report.Gaps()) != 0 {
		t.Fatalf("%v %+v", err, report.Gaps())
	}
	calls := g.RelationsFrom(g.Find("app.ts", pkg.Function, "run")[0].ID, pkg.Calls)
	if len(calls) != 2 {
		t.Fatalf("expected local make and text calls: %+v", calls)
	}
	if err := b.SetInputs(nil, nil); err != nil {
		t.Fatal(err)
	}
	_, report, err = b.Analyze(t.Context())
	if err != nil || len(report.Gaps()) == 0 || len(first.Report().Gaps()) != 0 {
		t.Fatalf("%v %+v", err, report.Gaps())
	}
}

// +case=Snapshot ownership and evidence limits include each call alternative.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationEnvironmentSignatureOwnership(t *testing.T) {
	call := []pkg.DeclarationSignature{{Min: 1, Max: 1, Result: "?", TypeParameter: 1, Identity: true}}
	method := []pkg.DeclarationSignature{{Min: 1, Max: -1, Result: "this"}}
	model := &pkg.TypeScriptDeclarations{
		Globals: map[string]pkg.DeclarationBinding{"identity": {Call: "?", Overloads: call}},
		Types: map[string]pkg.DeclarationMembers{"tool": {
			Methods:   map[string]string{"add": "?"},
			Overloads: map[string][]pkg.DeclarationSignature{"add": method},
		}},
	}
	if _, _, err := ecmascript.CopyDeclarations(model, 4); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	frozen, _, err := ecmascript.CopyDeclarations(model, 5)
	if err != nil {
		t.Fatal(err)
	}
	call[0] = pkg.DeclarationSignature{Result: "this"}
	if _, _, err := ecmascript.CopyDeclarations(model, 5); err == nil {
		t.Fatal("accepted this without a receiver")
	}
	call[0] = pkg.DeclarationSignature{Result: "string"}
	method[0].Min = -1
	if _, _, err := ecmascript.CopyDeclarations(model, 5); err == nil {
		t.Fatal("accepted negative minimum arity")
	}
	if !frozen.Globals["identity"].Overloads[0].Identity || frozen.Types["tool"].Overloads["add"][0].Min != 1 {
		t.Fatal("snapshot retained caller-owned signatures")
	}
}

// +case=Optional properties share the snapshot and budget of required members.
// +link=component://docs/frontend/typescript.md#声明环境
func TestOptionalDeclarationProperties(t *testing.T) {
	optional := map[string]string{"key": "string"}
	model := &pkg.TypeScriptDeclarations{Types: map[string]pkg.DeclarationMembers{"item": {
		Properties: map[string]string{"id": "number"}, Methods: map[string]string{"read": "?"},
		OptionalProperties: optional,
	}}}
	if _, _, err := ecmascript.CopyDeclarations(model, 3); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	frozen, _, err := ecmascript.CopyDeclarations(model, 4)
	if err != nil {
		t.Fatal(err)
	}
	delete(optional, "key")
	if frozen.Types["item"].OptionalProperties["key"] != "string" {
		t.Fatal("optional properties were not frozen")
	}
	for name, ref := range map[string]string{"id": "string", "read": "string", "other": "missing"} {
		optional[name] = ref
		if _, _, err := ecmascript.CopyDeclarations(model, 4); err == nil {
			t.Errorf("accepted invalid optional property %s", name)
		}
		delete(optional, name)
	}
}

// +case=Overload options belong to the snapshot and consume evidence.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationOptionOwnership(t *testing.T) {
	option := pkg.DeclarationOption{Property: "rich", Kind: "boolean", Value: "true"}
	options := []pkg.DeclarationOption{option}
	sigs := []pkg.DeclarationSignature{{Min: 1, Max: 1, Result: "string", Options: options}}
	model := &pkg.TypeScriptDeclarations{Globals: map[string]pkg.DeclarationBinding{"pick": {Call: "?", Overloads: sigs}}}
	if _, _, err := ecmascript.CopyDeclarations(model, 2); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	frozen, _, err := ecmascript.CopyDeclarations(model, 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []pkg.DeclarationOption{
		{Argument: -1, Property: "rich", Kind: "boolean", Value: "true"},
		{Argument: 1, Property: "rich", Kind: "boolean", Value: "true"},
		{Kind: "string"}, {Property: "rich", Kind: "boolean", Value: "yes"}, {Property: "rich", Kind: "unknown"},
	} {
		options[0] = bad
		if _, _, err := ecmascript.CopyDeclarations(model, 3); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if got := frozen.Globals["pick"].Overloads[0].Options[0]; got != option {
		t.Fatal(got)
	}
}

// +case=An external call and an object implementation have independent
// copies of their input contracts. Even an unknown position consumes evidence.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationParameterOwnership(t *testing.T) {
	inputs := []pkg.DeclarationParameter{{Type: "?"}, {Type: "string", Nullable: true}}
	methods := map[string][]pkg.DeclarationParameter{"run": inputs}
	model := &pkg.TypeScriptDeclarations{
		Globals: map[string]pkg.DeclarationBinding{"start": {Call: "?", Parameters: inputs}},
		Types:   map[string]pkg.DeclarationMembers{"task": {Methods: map[string]string{"run": "?"}, Parameters: methods}},
	}
	if _, _, err := ecmascript.CopyDeclarations(model, 6); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	frozen, _, err := ecmascript.CopyDeclarations(model, 7)
	if err != nil {
		t.Fatal(err)
	}
	inputs[1].Type = "missing"
	if _, _, err := ecmascript.CopyDeclarations(model, 7); err == nil {
		t.Fatal("accepted a dangling parameter type")
	}
	inputs[1].Type = "number"
	delete(methods, "run")
	methods["absent"] = inputs
	if _, _, err := ecmascript.CopyDeclarations(model, 7); err == nil {
		t.Fatal("accepted parameters without a method")
	}
	for _, params := range [][]pkg.DeclarationParameter{frozen.Globals["start"].Parameters, frozen.Types["task"].Parameters["run"]} {
		if len(params) != 2 || params[1].Type != "string" || !params[1].Nullable {
			t.Fatal(params)
		}
	}
}

// +case=The declaration format supports only whole-value nullability.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationNullableReferences(t *testing.T) {
	for _, ref := range []string{"Nullable<?>", "Nullable<missing>", "Nullable<>", "Nullable<string", "Nullable<Nullable<string>>", "Nullable<string>[]", "Promise<Nullable<string>>"} {
		model := &pkg.TypeScriptDeclarations{Globals: map[string]pkg.DeclarationBinding{"read": {Call: ref}}}
		if _, _, err := ecmascript.CopyDeclarations(model, 1); err == nil {
			t.Errorf("accepted %q", ref)
		}
	}
}

func TestIndexedDeclarationValidation(t *testing.T) {
	for _, binding := range []pkg.DeclarationBinding{
		{Call: "string", IndexedResult: true},
		{Call: "?", Parameters: []pkg.DeclarationParameter{{Type: "?", ReceiverArgument: true}}},
	} {
		env := &pkg.TypeScriptDeclarations{Globals: map[string]pkg.DeclarationBinding{"select": binding}}
		if _, _, err := ecmascript.CopyDeclarations(env, 10); err == nil {
			t.Fatalf("accepted %+v", binding)
		}
	}
}

func TestDeclarationVariants(t *testing.T) {
	parts := []string{"yes", "no"}
	tags := map[string]string{"ready": "true"}
	model := &pkg.TypeScriptDeclarations{Types: map[string]pkg.DeclarationMembers{
		"choice": {Variants: parts},
		"yes":    {Properties: map[string]string{"ready": "boolean"}, Literals: tags},
		"no":     {},
	}}
	if _, _, err := ecmascript.CopyDeclarations(model, 6); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	frozen, _, err := ecmascript.CopyDeclarations(model, 7)
	if err != nil {
		t.Fatal(err)
	}
	tags["ready"] = "maybe"
	if _, _, err := ecmascript.CopyDeclarations(model, 7); err == nil {
		t.Error("accepted invalid boolean literal")
	}
	tags["ready"] = "true"
	for _, id := range []string{"missing", "choice", "no"} {
		parts[0] = id
		if _, _, err := ecmascript.CopyDeclarations(model, 7); err == nil {
			t.Errorf("accepted invalid variant %q", id)
		}
	}
	if frozen.Types["choice"].Variants[0] != "yes" || frozen.Types["yes"].Literals["ready"] != "true" {
		t.Fatal("changed caller data affected frozen union")
	}
}

// +case=Receiver projections belong to the same frozen inventory as the members.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationProjectionOwnership(t *testing.T) {
	results := map[string]pkg.DeclarationProjection{"item": {TypeParameter: 2}}
	env := &pkg.TypeScriptDeclarations{Types: map[string]pkg.DeclarationMembers{"box": {Properties: map[string]string{"item": "?", "title": "string"}, ReceiverResults: results}}}
	if _, _, err := ecmascript.CopyDeclarations(env, 3); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	frozen, _, err := ecmascript.CopyDeclarations(env, 4)
	if err != nil {
		t.Fatal(err)
	}
	for key, slot := range map[string]int{"item": 0, "title": 1, "missing": 1} {
		results[key] = pkg.DeclarationProjection{TypeParameter: slot}
		if _, _, err := ecmascript.CopyDeclarations(env, 4); err == nil {
			t.Fatal("accepted invalid projection", key)
		}
		delete(results, key)
	}
	if frozen.Types["box"].ReceiverResults["item"].TypeParameter != 2 {
		t.Fatal("projection changed")
	}
}

// +case=Application arguments consume snapshot evidence. A malformed
// reference cannot introduce a library model or occupy a receiver slot.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationApplications(t *testing.T) {
	model := &pkg.TypeScriptDeclarations{
		Globals: map[string]pkg.DeclarationBinding{"rows": {Value: "Nullable<Promise<Map<string,row>>>"}},
		Types:   map[string]pkg.DeclarationMembers{"row": {}, "Map": {}, "a,b": {}},
	}
	if _, _, err := ecmascript.CopyDeclarations(model, 5); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	if _, _, err := ecmascript.CopyDeclarations(model, 6); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"Map", "a,b", "Set<boolean>", "ReadonlySet<row>[]", "ReadonlyMap<row,number>"} {
		model.Globals["rows"] = pkg.DeclarationBinding{Value: ref}
		if _, _, err := ecmascript.CopyDeclarations(model, 6); err != nil {
			t.Error(ref, err)
		}
	}
	for _, ref := range []string{
		"Map<row>", "Map<,row>", "Map<row,>", "Map<string,row,number>", "Set<>", "Set<row", "Set<row>>",
		"Map<?,row>", "Map<row,missing>", "Set<this>", "Set<row[]>", "Set<Nullable<row>>", "Set<Set<row>>",
		"Promise<Map<string,?>>", "ecmascript.Set<row>", "Other<row>",
	} {
		model.Globals["rows"] = pkg.DeclarationBinding{Value: ref}
		if _, _, err := ecmascript.CopyDeclarations(model, 10); err == nil {
			t.Errorf("accepted %q", ref)
		}
	}
	delete(model.Globals, "rows")
	model.Types["result"] = pkg.DeclarationMembers{
		Properties:      map[string]string{"rows": "Map<string,row>"},
		ReceiverResults: map[string]pkg.DeclarationProjection{"rows": {TypeParameter: 1}},
	}
	if _, _, err := ecmascript.CopyDeclarations(model, 10); err == nil {
		t.Fatal("accepted a receiver slot on a concrete application")
	}
}
