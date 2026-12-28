package ecmascript

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/compiler/analysis/inference"
	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Batch contract checks and missing receiver proofs before reference binding.
// Known selections and existing types keep their original meaning.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func projectMembers(ctx context.Context, g *ir.Graph, paths []string, limit int, rules module.Rules) error {
	if err := inference.PlanMemberReads(ctx, g, paths); err != nil {
		return err
	}
	// Keep the snapshot available for imported sources. Only owned paths are
	// checker roots and query sites, so sibling scripts cannot add ambient names.
	groups := map[string][]string{}
	var roots []string
	for _, name := range paths {
		root := g.Scope.Resolution.Owner(name).Root
		if groups[root] == nil {
			roots = append(roots, root)
		}
		groups[root] = append(groups[root], name)
	}
	for _, root := range roots {
		if err := componentMembers(ctx, g, groups[root], paths, g.Scope.Resolution.Components[root], limit, rules); err != nil {
			return err
		}
	}
	return nil
}

func componentMembers(ctx context.Context, g *ir.Graph, paths, sources []string, component pkg.Component, limit int, rules module.Rules) error {
	var sites []pkg.MemberSite
	var propertyUses map[pkg.MemberSite]pkg.RelationKind
	if component.TypeScriptProvider == nil {
		propertyUses = map[pkg.MemberSite]pkg.RelationKind{}
	}
	for _, path := range paths {
		f := g.Scope.Files[path]
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, i := range g.MemberUses[path] {
			ref := f.References[i]
			recv, ok := f.MemberReceivers[ref.Span]
			if !ok || g.Selections[ir.SourceLocation{Path: path, Span: ref.Span}].Known {
				continue
			}
			if len(g.Values.Read(ir.ExpressionKey{Path: path, Span: recv})) != 0 {
				continue
			}
			site := pkg.MemberSite{
				Path: path, Name: ref.Name, StartByte: ref.Start, EndByte: ref.End,
				ReceiverStartByte: recv.Start, ReceiverEndByte: recv.End,
			}
			sites = append(sites, site)
			if propertyUses != nil && !ref.TypeQuery {
				switch use := ref.UseKind(); use {
				case ir.NameUse, pkg.Reads:
					propertyUses[site] = pkg.Reads
				case pkg.Writes, ir.ReadWriteUse:
					propertyUses[site] = use
				}
			}
		}
	}
	if g.Plan.DemandDriven && component.TypeScriptProvider == nil {
		var err error
		sites, err = appendOperandSelectors(ctx, g, paths, sites)
		if err != nil {
			return err
		}
	}
	methods, err := methodCandidates(ctx, g, paths, limit)
	if err != nil {
		return err
	}
	batch := tsprogram.Batch{Charge: g.Values.Charge, SourceRoots: paths}
	if component.TypeScriptProvider == nil && component.TypeScriptLibrary != nil {
		batch.Names = make(map[pkg.Location]tsprogram.NameUse)
		for i, b := range g.Bindings {
			if err := ctx.Err(); err != nil {
				return err
			}
			if b.State != ir.Unresolved || b.Basis != "" || g.Scope.Resolution.Owner(b.Path).Root != component.Root {
				continue
			}
			file := g.Scope.Files[b.Path]
			if file.Language != "typescript" && file.Language != "tsx" {
				continue
			}
			ref := file.References[b.Reference]
			if ref.Member || ref.Receiver != "" || ref.BindingRoot != "" || ref.ComputedReceiver {
				continue
			}
			at := pkg.Location{Path: b.Path, StartByte: ref.Start, EndByte: ref.End}
			batch.Names[at] = tsprogram.NameUse{Binding: i, Space: ref.Space(), Callee: ref.UseKind() == ir.CallTargetUse}
		}
	}
	if len(sites)+len(methods)+len(batch.Names) == 0 {
		return nil
	}
	if err := g.Values.Charge(len(sites) + len(methods) + len(batch.Names)); err != nil {
		return err
	}
	operands := make(receiverOperands)
	project := pkg.ReceiverProject{
		Sources:   make(map[string]string, len(sources)),
		Imports:   make(map[string]map[string]string),
		Workspace: make(map[string]string),
	}
	for _, path := range sources {
		f := g.Scope.Files[path]
		project.Sources[path] = string(f.Source)
		for _, imp := range f.Imports {
			resolution, ok := g.Scope.Resolution.Import(f, imp)
			if !ok {
				continue
			}
			targets := project.Imports[path]
			if targets == nil {
				targets = make(map[string]string)
				project.Imports[path] = targets
			}
			target := ""
			if (resolution.Confidence == ir.Exact || resolution.ProjectWide) && len(resolution.Targets) == 1 {
				target = resolution.Targets[0]
				if resolution.ProjectWide {
					project.Workspace[imp.Path] = target
				} else if component.TypeScriptProvider == nil && imp.Form != ir.FormDynamic && !strings.HasPrefix(imp.Path, ".") &&
					!strings.HasPrefix(imp.Path, "/") && !strings.ContainsAny(imp.Path, "*:\\") && g.Scope.Files[target].Path != "" {
					// An explicit bare import constrains just this occurrence.
					batch.BindImport(path, imp.End, imp.Path, "/src/"+target)
				}
			}
			if prev, seen := targets[imp.Path]; seen && prev != target {
				target = ""
			}
			targets[imp.Path] = target
		}
	}
	provider := component.TypeScriptProvider
	queries := slices.Clone(sites)
	for _, m := range methods {
		queries = append(queries, m.site)
	}
	var results map[pkg.MemberSite]pkg.ReceiverType
	if provider != nil {
		results, err = provider(ctx, project, queries)
	} else {
		batch.ExternalImports = map[pkg.Location]bool{}
		for _, path := range sources {
			f := g.Scope.Files[path]
			external := g.Scope.Resolution.External[path]
			if f.Language == "javascript" || external == nil {
				continue
			}
			for i, imp := range f.Imports {
				if external.Import(i) {
					batch.ExternalImports[pkg.Location{Path: path, StartByte: imp.Start, EndByte: imp.End}] = true
				}
			}
		}
		batch.PropertyUses = propertyUses
		batch.Expressions = make(map[pkg.Location]tsprogram.Expression)
		batch.Projections, err = receiverProjections(ctx, g, sites, limit)
		if err != nil {
			return err
		}
		for _, site := range sites {
			if _, changed := batch.Projections[site]; changed {
				continue
			}
			inputs, err := operands.factoryPropertyInputs(ctx, g, site)
			if err != nil {
				return err
			}
			if len(inputs) > 1 {
				for _, rhs := range inputs[1:] {
					batch.Projections[site] = append(batch.Projections[site], tsprogram.Projection{Factory: inputs[0], Operand: rhs})
				}
			}
		}
		sdk, prepErr := declarationProject(ctx, g, paths, component, &batch)
		if prepErr != nil {
			return prepErr
		}
		results, err = sdk.Receivers(ctx, project, queries, &batch)
	}
	if err != nil {
		return err
	}
	if len(batch.DynamicReceivers) > 0 && g.DynamicReceivers == nil {
		g.DynamicReceivers = make(map[ir.SourceLocation]bool)
	}
	for _, site := range batch.DynamicReceivers {
		g.DynamicReceivers[ir.SourceLocation{Path: site.Path, Span: ir.Span{Start: site.StartByte, End: site.EndByte}}] = true
	}
	for _, i := range batch.ExternalNames {
		g.Bindings[i].Origin = pkg.OriginExternal
	}
	if err := recordMethods(ctx, g, methods, results); err != nil {
		return err
	}
	if len(sites) == 0 {
		return ctx.Err()
	}
	targets, err := indexSourceMembers(ctx, g, sources, results, &batch)
	if err != nil {
		return err
	}
	lookup := memberLookup(g, rules.MemberLookup(ctx, g, limit))
	// Validate original declarations first. A reaching callable may point
	// to a different selector in another file in this same program.
	if len(batch.Projections) > 0 {
		slices.SortStableFunc(sites, func(a, b pkg.MemberSite) int {
			_, pa := batch.Projections[a]
			_, pb := batch.Projections[b]
			if pa == pb {
				return 0
			}
			if pa {
				return 1
			}
			return -1
		})
	}
	for _, s := range sites {
		if err := ctx.Err(); err != nil {
			return err
		}
		if inputs, projected := batch.Projections[s]; projected {
			sel, err := targets.projectedSelection(ctx, g, s, inputs, batch.Results[s], operands)
			if err != nil {
				return err
			}
			at := ir.SourceLocation{Path: s.Path, Span: ir.Span{Start: s.StartByte, End: s.EndByte}}
			if sel.ProjectedOperand && inputs[0].Factory.Path != "" {
				if !targets.recordReturnedField(g, s, &batch) {
					sel = ir.Selection{Known: true}
				}
			}
			g.Selections[at] = sel
			recordArrayLoad(g, batch.Arrays[s], sel)
			if sel.ProjectedOperand && len(inputs) == 1 && inputs[0].Return {
				targets.recordExpression(g, s, &batch)
			}
			continue
		}
		if origins := batch.Results[s]; len(origins) > 0 {
			sel, err := targets.propertySelection(ctx, g, s, origins, operands)
			if err != nil {
				return err
			}
			at := ir.SourceLocation{Path: s.Path, Span: ir.Span{Start: s.StartByte, End: s.EndByte}}
			if sel.Known {
				if g.PropertyReferences == nil {
					g.PropertyReferences = make(map[ir.SourceLocation]ir.Selection)
				}
				g.PropertyReferences[at] = sel
			}
			continue
		}
		proof, ok := results[s]
		if !ok {
			if e := batch.Expressions[pkg.Location{Path: s.Path, StartByte: s.ReceiverStartByte, EndByte: s.ReceiverEndByte}]; e.Value.MayBeUndefined {
				targets.recordExpression(g, s, &batch)
			}
			if missing, found := batch.Missing[s]; found {
				owner, admitted := targets.types[sourceLocation(missing.Owner)]
				at := ir.SourceLocation{Path: s.Path, Span: ir.Span{Start: s.ReceiverStartByte, End: s.ReceiverEndByte}}
				if (!admitted && !missing.Composite) || g.Names[at].ValueSite != sourceLocation(missing.Binding) {
					continue
				}
				match, err := matchesReceiver(ctx, g, s, pkg.ReceiverType{}, false, false, operands)
				if err != nil {
					return err
				}
				if match {
					selector := ir.SourceLocation{Path: s.Path, Span: ir.Span{Start: s.StartByte, End: s.EndByte}}
					sel := ir.Selection{Known: true}
					if !missing.Composite {
						sel.Receiver = ir.Type{Symbol: g.Index.SymbolOf(owner).ID, Confidence: ir.Constrained}
					}
					g.Selections[selector] = sel
				}
			}
			continue
		}
		factory := proof.Function.Path != "" || proof.CalleeEndByte != 0
		if factory || proof.Member.Path != "" || proof.Class.Path != "" {
			matches, err := matchesReceiver(ctx, g, s, proof, factory, false, operands)
			if err != nil {
				return err
			}
			if proof.MemberOrigin != "" || proof.Builtin != "" || !matches {
				continue
			}
		}
		at := ir.SourceLocation{Path: s.Path, Span: ir.Span{Start: s.StartByte, End: s.EndByte}}
		if proof.Member.Path != "" {
			if proof.MemberOrigin != "" || proof.Builtin != "" {
				continue
			}
			if sel, ok := targets.selection(g, s.Name, proof); ok {
				if evidence := batch.Properties[s]; provider == nil && len(sel.Members) == 1 && !sel.Members[0].Inherited && (evidence == tsprogram.DirectProperty || evidence == tsprogram.MergedProperty) {
					ref := sel.Members[0].Ref
					parent := g.Scope.Files[ref.Path].Declarations[ref.Declaration].Parent
					if merged := len(g.Index.SymbolOf(ir.DeclarationRef(ref.Path, parent)).Declarations) > 1; merged == (evidence == tsprogram.MergedProperty) {
						sel.Members[0].Confidence, sel.Receiver.Confidence = ir.Exact, ir.Exact
					}
				}
				if err := g.Values.Charge(1); err != nil {
					return err
				}
				g.Selections[at] = sel
				if provider == nil {
					targets.recordExpression(g, s, &batch)
				}
			}
			continue
		}
		if proof.MemberOrigin != "" {
			if proof.MemberOrigin.OutsideRepository() && proof.Builtin == "" && proof.Class.Path == "" {
				// Origin alone does not establish a typed receiver. In particular,
				// a callback property must keep its unresolved dispatch reason.
				property := batch.Properties[s] == tsprogram.IndexRead || proof.CallableProperty
				g.Selections[at] = ir.Selection{
					Known: property, ExternalProperty: property,
					MemberOrigin: proof.MemberOrigin, ExternalCallable: proof.Method || proof.CallableProperty,
				}
				if len(batch.SummaryTypes) > 0 {
					targets.recordExpression(g, s, &batch)
				}
			}
			continue
		}
		var t ir.Type
		switch proof.Builtin {
		case "string", "number", "boolean", "?[]":
			if proof.Class.Path != "" {
				continue
			}
			t = declarationType(proof.Builtin)
		case "":
			ref, found := targets.classes[sourceLocation(proof.Class)]
			if !found {
				continue
			}
			t = ir.Type{Symbol: g.Index.SymbolOf(ref).ID, Confidence: ir.Constrained}
		default:
			continue
		}
		key := ir.ExpressionKey{Path: s.Path, Span: ir.Span{Start: s.ReceiverStartByte, End: s.ReceiverEndByte}}
		// The SDK has proved an array, even if its element type is
		// unavailable. A shape-only read must not imply an element result.
		if provider == nil && proof.Builtin == "?[]" && (s.Name == "join" || s.Name == "length") {
			key.Role = ir.ArrayReceiver
		}
		v, _ := g.Values.Lookup(key)
		if len(v.Types) > 0 && !v.Types[0].SameType(t) {
			return fmt.Errorf("conflicting receiver types in %s at byte %d", key.Path, key.Start)
		}
		sel, err := inference.Select(&g.Values, t, s.Name, lookup)
		if err != nil {
			return err
		}
		if provider == nil && key.Role != ir.ArrayReceiver {
			targets.recordExpression(g, s, &batch)
			if proved, ok := g.Values.Lookup(key); ok && len(proved.Types) == 1 && proved.Types[0].Intrinsic == t.Intrinsic {
				v.Inputs = proved.Inputs
			}
		}
		v.Types = ir.TypeSet{t}
		g.Values.Record(key, v)
		if sel.Known {
			g.Selections[at] = sel
		}
	}
	return ctx.Err()
}

// Restore only declarations and literal keys recorded by the single-file
// adapter. Neither an external file nor a guessed offset creates a symbol.
type literalMember struct {
	name string
	span ir.Span
}

type sourceMembers struct {
	functions  map[ir.SourceLocation]ir.Ref
	types      map[ir.SourceLocation]ir.Ref
	classes    map[ir.SourceLocation]ir.Ref
	members    map[ir.SourceLocation]ir.Ref
	properties map[ir.SourceLocation]literalMember
}

func sourceLocation(l pkg.Location) ir.SourceLocation {
	return ir.SourceLocation{Path: l.Path, Span: ir.Span{Start: l.StartByte, End: l.EndByte}}
}

func indexSourceMembers(ctx context.Context, g *ir.Graph, paths []string, results map[pkg.MemberSite]pkg.ReceiverType, batch *tsprogram.Batch) (sourceMembers, error) {
	wanted := map[ir.SourceLocation]bool{}
	add := func(proof pkg.ReceiverType) {
		if proof.Member.Path != "" {
			wanted[sourceLocation(proof.Member)] = true
		}
		if proof.Class.Path != "" {
			wanted[sourceLocation(proof.Class)] = true
		}
	}
	for _, proof := range results {
		add(proof)
	}
	for _, proof := range batch.Missing {
		if !proof.Composite {
			wanted[sourceLocation(proof.Owner)] = true
		}
	}
	for _, expr := range batch.Expressions {
		for _, field := range expr.Fields {
			wanted[sourceLocation(field)] = true
		}
		for _, sig := range expr.Signatures {
			wanted[sourceLocation(sig.Owner)] = true
			if sig.Result.Declaration.Path != "" {
				wanted[sourceLocation(sig.Result.Declaration)] = true
			}
			for _, p := range sig.Parameters {
				if p.Declaration.Path != "" {
					wanted[sourceLocation(p.Declaration)] = true
				}
			}
		}
		if expr.Value.Declaration.Path != "" {
			wanted[sourceLocation(expr.Value.Declaration)] = true
		}
		for _, v := range expr.Inputs {
			if v.Declaration.Path != "" {
				wanted[sourceLocation(v.Declaration)] = true
			}
		}
	}
	for _, proofs := range batch.Results {
		for _, proof := range proofs {
			add(proof)
		}
	}
	if len(wanted) == 0 {
		return sourceMembers{}, nil
	}
	targets := sourceMembers{functions: map[ir.SourceLocation]ir.Ref{}, types: map[ir.SourceLocation]ir.Ref{}, classes: map[ir.SourceLocation]ir.Ref{}, members: map[ir.SourceLocation]ir.Ref{}, properties: map[ir.SourceLocation]literalMember{}}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return sourceMembers{}, err
		}
		f := g.Scope.Files[path]
		for i, d := range f.Declarations {
			if d.NameSpan.End <= d.NameSpan.Start {
				continue
			}
			at := ir.SourceLocation{Path: path, Span: d.NameSpan}
			if !wanted[at] {
				continue
			}
			switch d.Kind {
			case "class":
				targets.classes[at] = ir.DeclarationRef(path, i)
				fallthrough
			case "interface":
				targets.types[at] = ir.DeclarationRef(path, i)
			case "function":
				targets.functions[at] = ir.DeclarationRef(path, i)
			case "field", "property", "method", "constant":
				targets.members[at] = ir.DeclarationRef(path, i)
			}
		}
		if f.Values != nil {
			for _, obj := range f.Values.Literals {
				for name, field := range obj.Fields {
					at := ir.SourceLocation{Path: path, Span: field.Key}
					if wanted[at] && !targets.members[at].IsDeclaration() {
						targets.properties[at] = literalMember{name, field.Span}
					}
				}
			}
		}
	}
	return targets, nil
}

func (targets sourceMembers) selection(g *ir.Graph, name string, proof pkg.ReceiverType) (ir.Selection, bool) {
	at := sourceLocation(proof.Member)
	sel := ir.Selection{Known: true, Receiver: ir.Type{Confidence: ir.Constrained}}
	if field, ok := targets.properties[at]; ok {
		if field.name != name {
			return ir.Selection{}, false
		}
		sel.Property = &ir.PropertySite{SourceLocation: ir.SourceLocation{Path: at.Path, Span: field.span}, Key: at.Span}
		return sel, true
	}
	ref, found := targets.members[at]
	if !found {
		return ir.Selection{}, false
	}
	d := g.Scope.Files[ref.Path].Declarations[ref.Declaration]
	if d.Name != name || d.Parent < 0 {
		return ir.Selection{}, false
	}
	match := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ref, Confidence: ir.Constrained}}
	if d.Kind == "constant" && g.Scope.Files[ref.Path].Declarations[d.Parent].Kind == "enum" {
		match.Confidence = ir.Exact
		sel.Receiver.Confidence = ir.Exact
	}
	if proof.Class.Path != "" {
		class, ok := targets.classes[sourceLocation(proof.Class)]
		if !ok {
			return ir.Selection{}, false
		}
		sel.Receiver.Symbol = g.Index.SymbolOf(class).ID
		match.Inherited = class != ir.DeclarationRef(ref.Path, d.Parent)
	}
	sel.Members = []ir.MethodTarget{match}
	return sel, true
}

// Multiple declarations of a data property are source evidence only.
// Each origin is validated against the original receiver at the read or write.
func (targets sourceMembers) propertySelection(ctx context.Context, g *ir.Graph, site pkg.MemberSite, proofs []pkg.ReceiverType, operands receiverOperands) (ir.Selection, error) {
	sel := ir.Selection{Known: true, Receiver: ir.Type{Confidence: ir.Constrained}}
	for _, proof := range proofs {
		ok, err := matchesReceiver(ctx, g, site, proof, proof.Function.Path != "", false, operands)
		if err != nil || !ok {
			return ir.Selection{}, err
		}
		part, ok := targets.selection(g, site.Name, proof)
		if !ok {
			return ir.Selection{}, nil
		}
		sel.Parts = append(sel.Parts, part)
	}
	return sel, nil
}

// +spec=The checker proves a declaration per reaching value. Require every
// origin before selecting the operation. A known gap precludes name fallback.
// +link=component://docs/compiler/analysis.md#复合类型与候选集合
func (targets sourceMembers) projectedSelection(ctx context.Context, g *ir.Graph, site pkg.MemberSite, inputs []tsprogram.Projection, proofs []pkg.ReceiverType, operands receiverOperands) (ir.Selection, error) {
	gap := ir.Selection{Known: true}
	if len(proofs) == 0 || len(proofs) != len(inputs) {
		return gap, nil
	}
	out := ir.Selection{Known: true, Receiver: ir.Type{Confidence: ir.Constrained}}
	seen := map[ir.Ref]bool{}
	for i, proof := range proofs {
		in := inputs[i]
		at := pkg.MemberSite{Path: in.Operand.Path, ReceiverStartByte: in.Operand.StartByte, ReceiverEndByte: in.Operand.EndByte}
		factory := proof.Function.Path != ""
		directCall := in.Call && in.Property == ""
		if directCall && (!factory || proof.CalleeEndByte != at.ReceiverEndByte) {
			return gap, nil
		}
		matches, err := matchesReceiver(ctx, g, at, proof, factory, directCall, operands)
		if !matches || err != nil {
			return gap, err
		}
		part, ok := targets.selection(g, site.Name, proof)
		if !ok {
			return gap, nil
		}
		if len(proofs) == 1 {
			out = part
			break
		}
		out.Parts = append(out.Parts, part)
		for _, m := range part.Members {
			if !seen[m.Ref] {
				seen[m.Ref] = true
				out.Members = append(out.Members, m)
			}
		}
	}
	out.ProjectedOperand = true
	return out, nil
}

// Index the source operands used to check the SDK result against runtime
// import bindings. Ordinary receiver proofs do not need these indexes.
type receiverOperands map[string]receiverSites

type receiverSites struct {
	returns, constructors map[Span]Span
}

func (operands receiverOperands) forFile(f ir.Facts) receiverSites {
	if sites, ok := operands[f.Path]; ok {
		return sites
	}
	sites := receiverSites{returns: map[Span]Span{}, constructors: map[Span]Span{}}
	for _, body := range f.StructuredFlow {
		if body.ResultSite.End == 0 || len(body.Actions) == 0 {
			continue
		}
		if jump, ok := body.Actions[len(body.Actions)-1].(ir.FlowJump); ok && jump.Kind == ir.Return {
			sites.returns[body.ResultSite] = jump.Result
		}
	}
	for _, call := range f.Calls {
		if call.Receiver == "" && len(call.Targets) == 1 && call.Targets[0].Kind == "constructor" {
			sites.constructors[call.Span] = call.NameSpan
		}
	}
	operands[f.Path] = sites
	return sites
}

// +spec=An imported instance needs a unique stable value binding. For factory
// results, the invocation must also agree with the checker's function identity.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func matchesReceiver(ctx context.Context, g *ir.Graph, site pkg.MemberSite, proof pkg.ReceiverType, factory, called bool, operands receiverOperands) (bool, error) {
	at := ir.SourceLocation{Path: site.Path, Span: Span{Start: site.ReceiverStartByte, End: site.ReceiverEndByte}}
	mixed, constructor := false, false
	seen := map[ir.SourceLocation]bool{}
	for at.End > at.Start && !seen[at] {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := g.Values.Charge(1); err != nil {
			return false, err
		}
		seen[at] = true
		f := g.Scope.Files[at.Path]
		v := f.Values
		if v == nil {
			return !factory && !mixed, nil
		}
		if v.Reassigned[at.Span] {
			return false, nil
		}
		expr := v.Values[at.Span]
		switch expr.Op {
		case ir.FunctionType:
			i, ok := v.FunctionLiterals[expr.Input]
			if !factory || !called || mixed || !ok {
				return false, nil
			}
			return sourceLocation(proof.Function) == (ir.SourceLocation{Path: at.Path, Span: f.Declarations[i].NameSpan}), nil
		case ir.CallResult:
			if !factory {
				return !mixed, nil
			}
			if called || expr.Input.End != proof.CalleeEndByte {
				return false, nil
			}
			called = true
			at.Span = expr.Input
		case ir.AliasValue:
			at.Span = expr.Input
		case ir.ValueName, ir.MemberValue:
			name, read := expr.Name, at.Span
			if expr.Op == ir.MemberValue {
				base := v.Values[expr.Input]
				item, ok := f.Lexical.ImportAt(base.Name, expr.Input, ir.ValueSpace)
				if !ok || !g.Index.BoundImports[item.Ref(f.Path)].Namespace {
					if factory {
						selected := g.Selections[ir.SourceLocation{Path: at.Path, Span: expr.Selector}]
						if !called || len(selected.Members) != 1 {
							return false, nil
						}
						ref := selected.Members[0].Ref
						d := g.Scope.Files[ref.Path].Declarations[ref.Declaration]
						if sourceLocation(proof.Function) != (ir.SourceLocation{Path: ref.Path, Span: d.NameSpan}) {
							return false, nil
						}
						factory = false
					}
					at.Span = expr.Input
					continue
				}
				name, read = base.Name, expr.Input
			}
			bs := f.Lexical.LookupIn(name, read, ir.ValueSpace)
			b := g.Names[at]
			imported := ir.HasImport(bs)
			if imported && (len(bs) != 1 || v.Reassigned[bs[0].NameSite] || len(b.Targets) != 1) {
				return false, nil
			}
			if len(b.Targets) > 0 {
				if len(b.Targets) != 1 || !b.Targets[0].IsDeclaration() {
					// A namespace object can itself be the receiver of ns.fn().
					return !factory && !mixed && imported && g.Index.BoundImports[bs[0].Item.Ref(f.Path)].Namespace, nil
				}
				t := b.Targets[0]
				target := g.Scope.Files[t.Path]
				d := target.Declarations[t.Declaration]
				decl := ir.SourceLocation{Path: t.Path, Span: d.NameSpan}
				if d.ImmutableBinding && !mixed {
					bindings := bs
					if imported {
						bindings = target.Lexical.LookupIn(d.Name, d.NameSpan, ir.ValueSpace)
					}
					mixed = len(bindings) == 1 && target.Lexical.HasMultipleBindings(bindings[0].Scope, d.Name)
				}
				if constructor && d.Kind == "class" {
					return decl == sourceLocation(proof.Class), nil
				}
				if factory && (d.Kind == "function" || d.ImmutableBinding && d.Callable) {
					if !called || sourceLocation(proof.Function) != decl || target.Values == nil || target.Values.Reassigned[d.NameSpan] {
						return false, nil
					}
					if !mixed {
						return true, nil
					}
					at = ir.SourceLocation{Path: t.Path, Span: operands.forFile(target).returns[d.NameSpan]}
					factory = false
					continue
				}
				if d.Kind != "variable" && !factory {
					return !mixed, nil
				}
				if !d.ImmutableBinding {
					return !factory && !imported && !mixed, nil
				}
			}
			if b.ValueSite.End == 0 {
				return !factory && !mixed && !imported && !(len(bs) == 1 && bs[0].BeforeInitialization(f.Lexical, read)), nil
			}
			if !factory && !imported && v.Values[b.ValueSite.Span].Op != ir.AliasValue {
				// A parameter or mutable local retains its checker flow type.
				return !mixed, nil
			}
			at = b.ValueSite
		default:
			if !mixed {
				return !factory, nil
			}
			if factory || constructor {
				return false, nil
			}
			at.Span = operands.forFile(f).constructors[at.Span]
			constructor = true
		}
	}
	return false, nil
}
