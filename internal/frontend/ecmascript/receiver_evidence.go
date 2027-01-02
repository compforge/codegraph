package ecmascript

import (
	"context"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Batch contract checks and missing receiver proofs before reference binding.
// Known selections and existing types keep their original meaning.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func componentMembers(ctx context.Context, g *ir.Graph, query extension.MemberQuery, limit int, rules module.Rules) error {
	paths, sources, component := query.Paths, query.Sources, query.Component
	sites := query.Sites
	methods, err := methodCandidates(ctx, g, paths, limit)
	if err != nil {
		return err
	}
	batch := tsprogram.Batch{Queries: tsprogram.Queries{Charge: g.Values.Charge, SourceRoots: paths}}
	if component.TypeScriptProvider == nil && component.TypeScriptLibrary != nil {
		batch.Queries.Names = make(map[pkg.Location]tsprogram.NameUse)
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
			batch.Queries.Names[at] = tsprogram.NameUse{Binding: i, Space: ref.Space(), Callee: ref.UseKind() == ir.CallTargetUse}
		}
	}
	if len(sites)+len(methods)+len(batch.Queries.Names) == 0 {
		return nil
	}
	if err := g.Values.Charge(len(sites) + len(methods) + len(batch.Queries.Names)); err != nil {
		return err
	}
	operands := make(receiverOperands)
	project := receiverProject(g, sources, component, &batch)
	provider := component.TypeScriptProvider
	queries := slices.Clone(sites)
	for _, m := range methods {
		queries = append(queries, m.site)
	}
	var results map[pkg.MemberSite]pkg.ReceiverType
	if provider != nil {
		results, err = provider(ctx, project, queries)
	} else {
		batch.Queries.ExternalImports = map[pkg.Location]bool{}
		for _, path := range sources {
			f := g.Scope.Files[path]
			external := g.Scope.Resolution.External[path]
			if f.Language == "javascript" || external == nil {
				continue
			}
			for i, imp := range f.Imports {
				if external.Import(i) {
					batch.Queries.ExternalImports[pkg.Location{Path: path, StartByte: imp.Start, EndByte: imp.End}] = true
				}
			}
		}
		batch.Queries.InlineReturns = func(at pkg.Location) ([]ir.Span, error) {
			if err := ensureReaching(ctx, g, []string{at.Path}, limit); err != nil {
				return nil, err
			}
			return g.Preparation.InlineSummaries[sourceLocation(at)].SynchronousReturns(), nil
		}
		batch.PropertyUses = query.PropertyUses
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
	// Only detached answers and projection inputs are read during lowering.
	batch.Queries.Release()
	if err != nil {
		return err
	}
	lowering := memberLowering{
		operands: operands, batch: &batch, results: results,
		lookup:      memberLookup(g, rules.MemberLookup(ctx, g, limit)),
		usesChecker: provider == nil,
	}
	return lowering.apply(ctx, g, query, methods)
}

func receiverProject(g *ir.Graph, sources []string, component pkg.Component, batch *tsprogram.Batch) pkg.ReceiverProject {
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
					batch.Queries.BindImport(path, imp.End, imp.Path, "/src/"+target)
				}
			}
			if prev, seen := targets[imp.Path]; seen && prev != target {
				target = ""
			}
			targets[imp.Path] = target
		}
	}
	return project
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
	for _, evidence := range batch.Evidence {
		if evidence.Declaration.Path != "" {
			wanted[sourceLocation(evidence.Declaration)] = true
		}
		for _, proof := range evidence.PropertyOrigins {
			add(proof)
		}
		for _, proof := range evidence.Operands {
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
		sel.Receiver.Symbol = g.SymbolOf(class).ID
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
				if !ok || !boundNamespace(g, item.Ref(f.Path)) {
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
			b := g.Resolution.Names.At(at)
			imported := ir.HasImport(bs)
			if imported && (len(bs) != 1 || v.Reassigned[bs[0].NameSite] || len(b.Targets) != 1) {
				return false, nil
			}
			if len(b.Targets) > 0 {
				if len(b.Targets) != 1 || !b.Targets[0].IsDeclaration() {
					// A namespace object can itself be the receiver of ns.fn().
					return !factory && !mixed && imported && boundNamespace(g, bs[0].Item.Ref(f.Path)), nil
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

func boundNamespace(x *ir.Graph, ref ir.Ref) bool {
	bound := x.Nodes[ref].BoundImport()
	return bound != nil && bound.Namespace != nil
}
