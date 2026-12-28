package tsprogram

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/bundled"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/collections"
	"github.com/buke/typescript-go-internal/v7/pkg/compiler"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Project owns the virtual checker inputs for one snapshot.
type Project pkg.TypeScriptLibrary

func (p Project) Clone() Project {
	out := Project{Files: maps.Clone(p.Files), Roots: slices.Clone(p.Roots), Paths: maps.Clone(p.Paths)}
	for name, targets := range p.Paths {
		out.Paths[name] = slices.Clone(targets)
	}
	return out
}

func validPath(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsRune(name, '\\')
}

func (p Project) program(ctx context.Context, project pkg.ReceiverProject, sourceRoots []string, summaries summaryImports) (*compiler.Program, error) {
	sources := project.Sources
	files := make(map[string]string, len(p.Files)+len(sources))
	roots := make([]tspath.RootedFilePath, 0, len(sources)+len(p.Roots))
	for name, source := range sources {
		if !validPath(name) {
			return nil, fmt.Errorf("invalid TypeScript source path %q", name)
		}
		files["/src/"+name] = source
		if sourceRoots == nil {
			roots = append(roots, tspath.RootedFilePath("/src/"+name))
		}
	}
	for _, name := range sourceRoots {
		roots = append(roots, tspath.RootedFilePath("/src/"+name))
	}
	slices.Sort(roots)
	for name, data := range p.Files {
		if !validPath(name) {
			return nil, fmt.Errorf("invalid TypeScript dependency path %q", name)
		}
		files["/node_modules/"+name] = data
	}
	// The SDK's in-memory host panics on a file used as a directory.
	for name := range files {
		for parent := path.Dir(name); parent != "/"; parent = path.Dir(parent) {
			if _, exists := files[parent]; exists {
				return nil, fmt.Errorf("TypeScript project file %q is also a directory", parent)
			}
		}
	}
	for _, name := range p.Roots {
		if _, ok := p.Files[name]; !ok {
			return nil, fmt.Errorf("missing TypeScript dependency root %q", name)
		}
		roots = append(roots, tspath.RootedFilePath("/node_modules/"+name))
	}
	paths := new(collections.OrderedMap[string, []string])
	var patterns []core.Pattern
	for _, name := range slices.Sorted(maps.Keys(p.Paths)) {
		paths.Set(name, p.Paths[name])
		if pattern := core.TryParsePattern(name); pattern.IsValid() && pattern.StarIndex >= 0 {
			patterns = append(patterns, pattern)
		}
	}
	// +spec=Workspace entries belong to this build only. Respect exact and
	// wildcard caller mappings, then check each import against the program.
	// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
	for _, name := range slices.Sorted(maps.Keys(project.Workspace)) {
		target := project.Workspace[name]
		if _, ok := sources[target]; !ok {
			continue
		}
		if _, set := p.Paths[name]; set || slices.ContainsFunc(patterns, func(pattern core.Pattern) bool { return pattern.Matches(name) }) {
			continue
		}
		paths.Set(name, []string{"/src/" + target})
	}
	host := Host(files)
	if len(summaries) > 0 {
		host = summaryHost{host, summaries}
	}
	return New(ctx, host, roots, paths)
}

func (p Project) Receivers(ctx context.Context, project pkg.ReceiverProject, sites []pkg.MemberSite, batch *Batch) (map[pkg.MemberSite]pkg.ReceiverType, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sources := project.Sources
	var sourceRoots []string
	var summaries summaryImports
	if batch != nil {
		summaries = batch.summaries
		sourceRoots = batch.SourceRoots
	}
	program, err := p.program(ctx, project, sourceRoots, summaries)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	blocked := conflictingImports(program, project.Imports, summaries)
	c, release := program.GetTypeChecker(ctx)
	defer release()
	wanted := make(map[pkg.MemberSite]bool, len(sites))
	files := map[string]bool{}
	for _, site := range sites {
		wanted[site] = true
		files[site.Path] = true
	}
	if batch != nil {
		for at := range batch.Names {
			files[at.Path] = true
		}
	}
	result := batch
	if batch == nil {
		batch = &Batch{}
	} else {
		pending := *batch
		pending.ExternalNames = nil
		pending.declarations = nil
		pending.Properties = nil
		pending.DynamicReceivers = nil
		pending.Missing = nil
		pending.Arrays = nil
		if batch.Expressions != nil {
			pending.Expressions = make(map[pkg.Location]Expression)
		}
		pending.Projections = maps.Clone(batch.Projections)
		batch = &pending
	}
	batch.ReadDeclarations = make(map[pkg.MemberSite]pkg.Location)
	batch.Results = make(map[pkg.MemberSite][]pkg.ReceiverType)
	positions := map[pkg.Location]*ast.Node{}
	ends := map[string]map[int]bool{}
	for _, site := range sites {
		for _, input := range batch.Projections[site] {
			at := input.Operand
			if _, admitted := sources[at.Path]; !admitted {
				continue
			}
			files[at.Path] = true
			if ends[at.Path] == nil {
				ends[at.Path] = map[int]bool{}
			}
			ends[at.Path][at.EndByte] = true
			positions[at] = nil
		}
	}
	projected := map[pkg.MemberSite]*ast.Node{}
	flow := flowChecks{
		Batch:         batch,
		writes:        map[*ast.SourceFile][]*ast.Node{},
		constructors:  map[*ast.Node]constructorWrites{},
		privateFields: map[*ast.Node]bool{},
	}
	out := map[pkg.MemberSite]pkg.ReceiverType{}
	origins := receiverOrigins{
		signatureFiles:    batch.SignatureFiles,
		copies:            map[*ast.Node]receiverOrigin{},
		results:           map[*ast.Node]pkg.Location{},
		dependencyResults: map[*ast.Node]bool{},
	}
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sf := program.GetSourceFile(tspath.RootedFilePath("/src/" + path))
		if sf == nil || blocked[sf.FileName().AsString()] || sf.Text() != sources[path] {
			continue
		}
		type checkedSite struct {
			site       pkg.MemberSite
			recv, name *ast.Node
			typ        *checker.Type
			optional   bool
		}
		var checked []checkedSite
		unmatched := map[pkg.MemberSite]bool{}
		var visit func(*ast.Node) bool
		visit = func(n *ast.Node) bool {
			if ctx.Err() != nil {
				return true
			}
			if len(batch.Names) > 0 && ast.IsIdentifier(n) {
				at := pkg.Location{Path: path, StartByte: scanner.GetTokenPosOfNode(n, sf, false), EndByte: n.End()}
				if use, ok := batch.Names[at]; ok && dependencyName(c, n, use.Space) &&
					(!use.Callee || dependencyInvocation(c, n)) {
					batch.ExternalNames = append(batch.ExternalNames, use.Binding)
				}
			}
			if ends[path][n.End()] && (ast.IsExpression(n) || ast.IsBindingElement(n)) {
				at := pkg.Location{Path: path, StartByte: scanner.GetTokenPosOfNode(n, sf, false), EndByte: n.End()}
				if old, ok := positions[at]; ok && old == nil {
					positions[at] = n
				}
			}
			if (ast.IsIdentifier(n) || ast.IsAccessExpression(n)) && ast.IsAssignmentTarget(n) ||
				ast.IsAccessExpression(n) && ast.IsDeleteExpression(ast.WalkUpParenthesizedExpressions(n.Parent)) {
				flow.writes[sf] = append(flow.writes[sf], n)
			}
			if ast.IsMethodDeclaration(n) && ast.IsClassDeclaration(n.Parent) {
				checkContracts(ctx, c, sf, path, n, wanted, out)
			}
			recv, name := MemberOperand(n)
			if ast.IsQualifiedName(n) {
				recv, name = n.AsQualifiedName().Left, n.AsQualifiedName().Right
			}
			if recv != nil {
				site := pkg.MemberSite{Path: path, Name: name.Text(),
					StartByte: scanner.GetTokenPosOfNode(name, sf, false), EndByte: name.End(),
					ReceiverStartByte: scanner.GetTokenPosOfNode(recv, sf, false), ReceiverEndByte: recv.End()}
				if wanted[site] {
					if err = batch.charge(); err != nil {
						return true
					}
					if ast.IsQualifiedName(n) || ast.IsPropertyAccessExpression(n) {
						if proof, ok := batch.namespaceExport(c, recv, name); ok {
							out[site] = proof
							return n.ForEachChild(visit)
						}
						if ast.IsQualifiedName(n) {
							if proof, ok := queriedMember(c, recv, name); ok {
								out[site] = proof
							}
							return n.ForEachChild(visit)
						}
					}
					if inputs, replace := batch.Projections[site]; replace {
						if len(inputs) > 0 && (inputs[0].Factory.Path != "" && c.GetTypeAtLocation(recv).Flags()&checker.TypeFlagsAny == 0 || origins.declaredRead(ctx, c, recv) || len(inputs) == 2 && inputs[0].Call && inputs[0].Property == "get" && ordinaryLookup(c, recv)) {
							delete(batch.Projections, site)
						} else {
							projected[site] = recv
							return n.ForEachChild(visit)
						}
					}
					t, slotErr := batch.awaitedSlot(c, recv, readType(c, recv))
					if slotErr != nil {
						err = slotErr
						return true
					}
					if batch.rejectedClass(c, site, recv, t) {
						return n.ForEachChild(visit)
					}
					if dynamic, checkErr := batch.dynamicReceiver(c, recv, t); checkErr != nil {
						err = checkErr
						return true
					} else if dynamic {
						batch.DynamicReceivers = append(batch.DynamicReceivers, site)
					}
					match := checkedSite{site: site, recv: recv, name: name, typ: t}
					if batch.Expressions != nil && t != nil && t.IsUnion() && len(t.Types()) == 2 && ast.IsIdentifier(recv) && (t.Types()[0].Flags()|t.Types()[1].Flags())&checker.TypeFlagsUndefined != 0 {
						if err = batch.charge(); err != nil {
							return true
						}
						match.optional = optionalAlias(c, recv, t)
					}
					if projected, tupleErr := batch.projectTuple(ctx, c, origins, site, recv, name, t); tupleErr != nil {
						err = tupleErr
						return true
					} else if projected {
						checked = append(checked, match)
						return n.ForEachChild(visit)
					}
					if typ, ok := batch.receiverType(ctx, program, c, site, recv, name, origins, t); ok {
						checked = append(checked, match)
						out[site] = typ
					} else if len(batch.ExternalImports) != 0 && t != nil && t.Flags()&checker.TypeFlagsAny != 0 {
						unmatched[site] = true
						checked = append(checked, match)
					} else if absent, missingErr := batch.missingMember(c, site, recv, name); missingErr != nil {
						err = missingErr
						return true
					} else if absent {
						checked = append(checked, match)
					} else if proofs, propertyErr := batch.propertyOrigins(ctx, c, origins, site, recv, name); propertyErr != nil {
						err = propertyErr
						return true
					} else if len(proofs) > 0 {
						checked = append(checked, match)
						batch.Results[site] = proofs
					} else if match.optional {
						checked = append(checked, match)
					}
				}
			}
			return n.ForEachChild(visit)
		}
		sf.ForEachChild(visit)
		if err != nil {
			return nil, err
		}
		for _, match := range checked {
			propertyRead := batch.PropertyUses[match.site] == pkg.Reads &&
				(out[match.site].Member.Path != "" || len(batch.Results[match.site]) > 0)
			if ok, err := flow.acceptsFlow(ctx, c, match.recv, propertyRead); err != nil {
				return nil, err
			} else if !ok {
				delete(out, match.site)
				delete(batch.Missing, match.site)
				delete(batch.Results, match.site)
				continue
			}
			if unmatched[match.site] {
				x := externalSource{Checker: c, flowChecks: flow, seen: map[*ast.Node]bool{}}
				if x.external(match.recv, false) {
					call := match.name.Parent.Parent
					out[match.site] = pkg.ReceiverType{MemberOrigin: pkg.OriginExternal, Method: ast.IsCallExpression(call) && call.Expression() == match.name.Parent}
				} else if local := x.extension(match.recv); local != nil {
					if sym := c.GetPropertyOfType(local, match.site.Name); sym != nil && sym.Flags()&ast.SymbolFlagsOptional == 0 {
						if proof, ok := sourceMember(c, local, match.recv, c.GetRootSymbols(sym)); ok {
							out[match.site] = proof
						} else if bundledSymbol(sym) {
							out[match.site] = pkg.ReceiverType{MemberOrigin: pkg.OriginBuiltin, Method: sym.Flags()&ast.SymbolFlagsMethod != 0}
						}
					}
				}
				if x.err != nil {
					return nil, x.err
				}
			}
			if typ, ok := out[match.site]; ok {
				if complete, err := batch.coversEnumeration(ctx, c, match.recv, match.site.Name, typ.Member); err != nil {
					return nil, err
				} else if !complete {
					delete(out, match.site)
					continue
				}
				if err := batch.recordProperty(c, match.site, typ, match.recv, match.name); err != nil {
					return nil, err
				}
				if !typ.Method && (typ.MemberOrigin == pkg.OriginExternal || batch.Properties[match.site] == IndexRead) {
					if ok, err := batch.dependencyPropertyCall(ctx, c, origins, match.typ, match.recv, match.name); err != nil {
						return nil, err
					} else if ok {
						out[match.site] = pkg.ReceiverType{MemberOrigin: pkg.OriginExternal, CallableProperty: true}
					}
				}
				if typ.Member.Path == "" && len(batch.SummaryTypes) == 0 && !(typ.Builtin != "" && ast.IsElementAccessExpression(match.recv)) {
					continue
				}
			} else if !match.optional {
				continue
			}
			if err := flow.recordExpression(ctx, c, match.site, match.recv, match.typ, match.optional); err != nil {
				return nil, err
			}
		}
	}
	for _, site := range sites {
		recv := projected[site]
		if recv == nil {
			continue
		}
		// Flow supplies the concrete values. Only the checker at this
		// read can exclude a missing property on another branch.
		if slices.ContainsFunc(batch.Projections[site], func(p Projection) bool { return p.RequirePresent }) {
			if err := batch.charge(); err != nil {
				return nil, err
			}
			if !presentRead(c, recv) {
				continue
			}
			if ok, err := flow.acceptsFlow(ctx, c, recv, false); err != nil {
				return nil, err
			} else if !ok {
				continue
			}
		}
		inputs := batch.Projections[site]
		if len(inputs) > 0 && inputs[0].Property == "get" && inputs[0].Call && ast.IsCallExpression(recv) && len(recv.Arguments()) == 1 {
			if err := batch.charge(); err != nil {
				return nil, err
			}
			choice := mapBranches(c, recv)
			if choice == nil || len(inputs) != 2 || !inputs[1].Call || inputs[1].Property != "get" || positions[inputs[0].Operand] != choice.WhenTrue || positions[inputs[1].Operand] != choice.WhenFalse {
				continue
			}
		}
		var read *projectedRead
		use := batch.PropertyUses[site]
		if len(inputs) > 0 && (use == pkg.Reads || use == ir.CallTargetUse && ast.IsIdentifier(recv)) {
			read = &projectedRead{}
			id := ast.SkipOuterExpressions(recv, ast.OEKParentheses|ast.OEKNonNullAssertions)
			if ast.IsIdentifier(id) {
				if ok, err := flow.acceptsFlow(ctx, c, id, true); err != nil {
					return nil, err
				} else if ok {
					read.narrowed = c.GetTypeAtLocation(id)
				}
			}
		}
		local := annotatedLocal(c, recv)
		var all []pkg.ReceiverType
		for _, input := range inputs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := batch.charge(); err != nil {
				return nil, err
			}
			operand := positions[input.Operand]
			if operand == nil {
				all = nil
				break
			}
			if valid, err := flow.acceptsFlow(ctx, c, operand, false); err != nil {
				return nil, err
			} else if !valid {
				all = nil
				break
			}
			proof, ok := origins.project(ctx, c, site.Name, read, recv, operand, input)
			instance := ast.IsIdentifier(recv) && ast.IsNewExpression(ast.SkipParentheses(operand)) && input.Property == "" && !input.Call && !input.MapCallback && !input.ArrayElement
			if !ok || (instance || local != nil && len(batch.Projections[site]) > 1) && !origins.assignedInstance(ctx, c, recv, local, operand, proof) {
				all = nil
				break
			}
			if input.Return && len(batch.Projections[site]) == 1 && batch.Expressions != nil {
				if err := batch.recordReturn(ctx, c, origins, site, operand, input, proof); err != nil {
					return nil, err
				}
			}
			all = append(all, proof)
		}
		if len(all) > 0 {
			if read != nil {
				member := all[0].Member
				agree := !slices.ContainsFunc(all[1:], func(p pkg.ReceiverType) bool { return p.Member != member })
				switch {
				case use == ir.CallTargetUse && read.requireAgreement:
					if !agree || !read.matchesSignature(c, site.Name, member) {
						continue
					}
					batch.ReadDeclarations[site] = member
				case use == pkg.Reads && !agree:
					if field := read.fieldDeclaration(c, site.Name, recv, inputs, positions, all); field.Path != "" {
						batch.ReadDeclarations[site] = field
					} else if read.requireAgreement {
						continue
					}
				}
			}
			if inputs[0].Factory.Path != "" {
				if ok, err := batch.returnedField(ctx, c, origins, site, recv, positions, all); err != nil {
					return nil, err
				} else if !ok {
					continue
				}
			}
			batch.Results[site] = all
		} else {
			var proof pkg.ReceiverType
			var ok bool
			var err error
			switch {
			case ast.IsIdentifier(recv):
				proof, ok, err = flow.narrowedField(ctx, c, site, recv, inputs, positions)
			case use == pkg.Reads && ast.IsAccessExpression(recv):
				if proof, ok = nestedFieldDeclaration(c, recv, site.Name); ok {
					ok, err = flow.declaredSlot(ctx, c, recv, inputs, positions)
				}
			}
			if err != nil {
				return nil, err
			}
			if ok {
				delete(batch.Projections, site)
				batch.Results[site] = []pkg.ReceiverType{proof}
				continue
			}
		}
		if err := batch.arrayLoad(ctx, c, site, recv, positions); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if result != nil {
		batch.declarations = nil
		*result = *batch
	}
	return out, nil
}

// +spec=Explicit import decisions constrain checker evidence. When a
// resolution disagrees, decline the file and its transitive importers.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func conflictingImports(program *compiler.Program, imports map[string]map[string]string, summaries summaryImports) map[string]bool {
	if len(imports) == 0 && len(summaries) == 0 {
		return nil
	}
	users := map[string][]string{}
	var pending []string
	for _, file := range program.SourceFiles() {
		name := file.FileName().AsString()
		want := imports[strings.TrimPrefix(name, "/src/")]
		matched := make(map[string]bool)
		conflict := false
		for _, spec := range file.Imports() {
			resolved := program.GetResolvedModuleFromModuleSpecifier(file, spec)
			target := ""
			if resolved != nil && resolved.ResolvedFileName != "" {
				target = resolved.ResolvedFileName.AsString()
				users[target] = append(users[target], name)
			}
			// A written import may guess a private name, even via a relative
			// path or escape. Check the resolved file against the source occurrence.
			if len(summaries) > 0 && strings.HasPrefix(target, "/node_modules/.codegraph/") {
				if use, ok := summaries[name][spec.End()]; !ok || use.target != target || spec.Text() != target {
					conflict = true
				}
				continue
			}
			if use, ok := summaries[name][spec.End()]; ok && strings.HasPrefix(use.target, "/src/") {
				if target != use.target || spec.Text() != target || "/src/"+want[use.spec] != target {
					conflict = true
				}
				matched[use.spec] = true
				continue
			}
			if expected, ok := want[spec.Text()]; ok {
				if expected == "" || target != "/src/"+expected {
					conflict = true
				}
				matched[spec.Text()] = true
			}
		}
		if conflict || len(matched) != len(want) {
			pending = append(pending, name)
		}
	}
	blocked := map[string]bool{}
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		if blocked[name] {
			continue
		}
		blocked[name] = true
		pending = append(pending, users[name]...)
	}
	return blocked
}

// +spec=typeof selects the declaration in value space, including through
// type-only imports. No runtime receiver or dispatch is required.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func queriedMember(c *checker.Checker, recv, name *ast.Node) (pkg.ReceiverType, bool) {
	if !ast.IsPartOfTypeQuery(name) {
		return pkg.ReceiverType{}, false
	}
	t := c.GetTypeAtLocation(recv)
	if t == nil || t.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 || c.IsNullableType(t) {
		return pkg.ReceiverType{}, false
	}
	sym := c.GetSymbolAtLocation(name)
	if sym == nil || sym.CheckFlags()&ast.CheckFlagsPartial != 0 {
		return pkg.ReceiverType{}, false
	}
	roots := c.GetRootSymbols(sym)
	if sym.Flags()&ast.SymbolFlagsOptional != 0 {
		if d := optionalDeclaration(sym, roots); d != nil {
			return sourceMemberDeclaration(c, t, recv, d)
		}
		return pkg.ReceiverType{}, false
	}
	return sourceMember(c, t, recv, roots)
}

// +spec=The short-circuit marker belongs to the chain, not to the
// receiver or callable on the path that reaches the next operation.
// Preserve a declared undefined and the boundary of a parenthesized chain.
// +link=component://docs/frontend/typescript.md#可选链中的回调参数
func chainOperandType(c *checker.Checker, expr *ast.Node, t *checker.Type) *checker.Type {
	if t != nil && ast.IsOptionalChain(expr) && !ast.IsOutermostOptionalChain(expr) {
		return c.GetNonOptionalType(t)
	}
	return t
}

// +spec=All declarations behind a member must agree on its origin. A
// property can establish a read even when its value has no known type.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func (b *Batch) receiverType(ctx context.Context, p *compiler.Program, c *checker.Checker, site pkg.MemberSite, recv, name *ast.Node, origins receiverOrigins, t *checker.Type) (pkg.ReceiverType, bool) {
	t = chainOperandType(c, recv, t)
	if t == nil || t.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 ||
		c.IsNullableType(t) && !ast.IsOptionalChainRoot(name.Parent) || conflictingReceiver(c, recv) ||
		t.IsUnion() && slices.ContainsFunc(t.Types(), func(v *checker.Type) bool { return v.Flags()&checker.TypeFlagsVoid != 0 }) {
		return pkg.ReceiverType{}, false
	}
	sym := c.GetSymbolAtLocation(name)
	if ast.IsBindingElement(name.Parent) || ast.IsElementAccessExpression(name.Parent) || sym == nil && t != c.GetTypeAtLocation(recv) {
		sym = c.GetPropertyOfType(t, name.Text())
	}
	if indexedRead(c, t, name, sym) {
		return pkg.ReceiverType{MemberOrigin: pkg.OriginBuiltin}, true
	}
	if sym == nil || sym.CheckFlags()&ast.CheckFlagsPartial != 0 {
		return pkg.ReceiverType{}, false
	}
	if sym.Flags()&ast.SymbolFlagsOptional != 0 {
		return b.optionalDependency(c, site, recv, name, t, sym)
	}
	roots := c.GetRootSymbols(sym)
	if len(roots) == 1 && len(roots[0].Declarations()) == 2 {
		a, b := roots[0].Declarations()[0], roots[0].Declarations()[1]
		if ast.IsAccessor(a) && ast.IsAccessor(b) && a.Kind != b.Kind && a.Parent == b.Parent && stableReceiver(c, t, recv) {
			if ast.IsSetAccessorDeclaration(a) != ast.IsAssignmentTarget(name.Parent) {
				a = b
			}
			if member := sourceName(a); member.Path != "" {
				return origins.factoryProof(ctx, c, recv, pkg.ReceiverType{Member: member})
			}
		}
	}
	if proof, ok := sourceMember(c, t, recv, roots); ok {
		return origins.factoryProof(ctx, c, recv, proof)
	}
	var origin pkg.TargetOrigin
	method := true
	for _, root := range roots {
		if len(root.Declarations()) == 0 || root.Flags()&ast.SymbolFlagsOptional != 0 {
			return pkg.ReceiverType{}, false
		}
		for _, d := range root.Declarations() {
			file := ast.GetSourceFileOfNode(d)
			if file == nil || !file.IsDeclarationFile || HasBindingError(file, d) {
				return pkg.ReceiverType{}, false
			}
			var from pkg.TargetOrigin
			switch {
			case bundled.IsBundled(file.FileName().AsString()) && p.IsSourceFileDefaultLibrary(file.PathKey()):
				from = pkg.OriginBuiltin
			case strings.HasPrefix(file.FileName().AsString(), "/node_modules/"):
				from = pkg.OriginExternal
			default:
				return pkg.ReceiverType{}, false
			}
			if origin != "" && origin != from {
				return pkg.ReceiverType{}, false
			}
			origin = from
			switch {
			case ast.IsMethodDeclaration(d), ast.IsMethodSignatureDeclaration(d):
			case ast.IsPropertyDeclaration(d), ast.IsPropertySignatureDeclaration(d):
				if len(root.Declarations()) != 1 {
					return pkg.ReceiverType{}, false
				}
				method = false
			default:
				return pkg.ReceiverType{}, false
			}
		}
	}
	// Keep the existing receiver proof when the SDK can supply one.
	// Other members need no fabricated receiver or modeled result type.
	if origin == pkg.OriginBuiltin {
		switch {
		case t.Flags()&checker.TypeFlagsStringLike != 0:
			return pkg.ReceiverType{Builtin: "string"}, true
		case t.Flags()&checker.TypeFlagsNumberLike != 0:
			return pkg.ReceiverType{Builtin: "number"}, true
		case t.Flags()&checker.TypeFlagsBooleanLike != 0:
			return pkg.ReceiverType{Builtin: "boolean"}, true
		case c.IsArrayType(t):
			return pkg.ReceiverType{Builtin: "?[]"}, true
		}
	}
	return pkg.ReceiverType{MemberOrigin: origin, Method: method}, origin != ""
}

func sourceName(decl *ast.Node) pkg.Location {
	return sourceToken(decl.Name())
}

func sourceToken(token *ast.Node) pkg.Location {
	if token == nil {
		return pkg.Location{}
	}
	file := ast.GetSourceFileOfNode(token)
	if file == nil || !strings.HasPrefix(file.FileName().AsString(), "/src/") || HasBindingError(file, token) {
		return pkg.Location{}
	}
	return pkg.Location{Path: strings.TrimPrefix(file.FileName().AsString(), "/src/"), StartByte: scanner.GetTokenPosOfNode(token, file, false), EndByte: token.End()}
}

// +spec=An unbound value type can change a member's signature without
// changing its declaration. Only an open key set or key remapping can
// change which members survive a mapped type.
// +link=component://docs/frontend/typescript.md#泛型别名的成员
func openMappedKeys(c *checker.Checker, t *checker.Type) bool {
	if t.IsUnion() || t.IsIntersection() {
		for _, part := range t.Types() {
			if openMappedKeys(c, part) {
				return true
			}
		}
		return false
	}
	if t.Flags()&checker.TypeFlagsObject == 0 || t.ObjectFlags()&checker.ObjectFlagsMapped == 0 {
		return false
	}
	mapped := t.AsMappedType()
	mapped.ResolveComponents(c, t)
	return openOperand(mapped.ConstraintType()) || mapped.NameType() != nil && openOperand(mapped.NameType())
}

func stableReceiver(c *checker.Checker, t *checker.Type, recv *ast.Node) bool {
	if openMappedKeys(c, t) {
		return false
	}
	if ast.IsCallExpression(recv) && slices.ContainsFunc(recv.Arguments(), ast.IsSpreadElement) {
		return false
	}
	if base, _ := MemberOperand(recv); base != nil && base.Kind == ast.KindThisKeyword {
		return contextualInputs(c, ast.GetThisContainer(base, true, false))
	}
	if ast.IsObjectBindingPattern(recv) {
		// Nested keys still depend on the callback's entire argument.
		root := ast.GetRootDeclaration(recv.Parent)
		return !ast.IsParameterDeclaration(root) || stableParameter(c, root, c.GetTypeAtLocation(root.Name()))
	}
	if !ast.IsIdentifier(recv) {
		return true
	}
	sym := c.GetSymbolAtLocation(recv)
	if sym == nil || len(sym.Declarations()) != 1 {
		return true
	}
	decl := sym.Declarations()[0]
	return !ast.IsParameterDeclaration(decl) || stableParameter(c, decl, t)
}

func stableParameter(c *checker.Checker, decl *ast.Node, t *checker.Type) bool {
	if decl.Type() != nil {
		return true
	}
	fn := decl.Parent
	if !contextualInputs(c, fn) || !stableContext(c, fn, decl, t) {
		return false
	}
	if ast.IsMethodDeclaration(fn) && ast.IsComputedPropertyName(fn.Name()) {
		return false
	}
	call := fn.Parent
	if !ast.IsCallExpression(call) {
		return true
	}
	if slices.ContainsFunc(call.Arguments(), ast.IsSpreadElement) {
		return false
	}
	callee := call.Expression()
	// +spec=super(...) contextually types its callbacks through the
	// base constructor, even though its syntax is a call expression.
	// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
	if callee.Kind == ast.KindSuperKeyword {
		signatures := c.GetConstructSignatures(c.GetTypeAtLocation(callee))
		resolved := c.GetResolvedSignature(call)
		return len(signatures) == 1 && resolved != nil && resolved.Declaration() == signatures[0].Declaration() && consistentArguments(c, call, resolved)
	}
	signatures := c.GetCallSignatures(chainOperandType(c, callee, c.GetTypeAtLocation(callee)))
	if len(signatures) <= 1 {
		return len(signatures) == 1 && compatibleImplementation(c, call, fn, decl, t, signatures[0])
	}
	// +why=The SDK instantiates a library callback after selecting the overload
	// by arity, explicit type arguments and seed. Unapplied overloads retain
	// unrelated type parameters and cannot verify this input slot.
	if resolved := c.GetResolvedSignature(call); resolved != nil && resolved.Declaration() != nil &&
		bundled.IsBundled(ast.GetSourceFileOfNode(resolved.Declaration()).FileName().AsString()) {
		index := slices.Index(call.Arguments(), fn)
		if index < 0 || len(call.Arguments()) < resolved.MinArgumentCount() {
			return false
		}
		input := c.GetContextualTypeForArgumentAtIndex(call, index)
		return input != nil && len(c.GetCallSignatures(c.GetNonNullableType(input))) == 1
	}
	// +why=Overloads can differ in their result while agreeing on the
	// callback input. Require the same SDK type at this parameter on every path.
	arg, param := slices.Index(call.Arguments(), fn), slices.Index(fn.Parameters(), decl)
	if arg < 0 || param < 0 {
		return false
	}
	for _, sig := range signatures {
		callback := c.GetCallSignatures(c.GetTypeAtPosition(sig, arg))
		if len(callback) != 1 || c.GetTypeAtPosition(callback[0], param) != t {
			return false
		}
	}
	return true
}

func contextualInputs(c *checker.Checker, fn *ast.Node) bool {
	if fn == nil || !ast.IsFunctionLike(fn) || ast.GetThisParameter(fn) != nil {
		return true
	}
	parent := ast.WalkUpParenthesizedExpressions(fn.Parent)
	if parent != nil && ast.IsPropertyAssignment(parent) {
		parent = parent.Parent
	}
	if parent == nil || !ast.IsObjectLiteralExpression(parent) {
		return true
	}
	call := ast.WalkUpParenthesizedExpressions(parent.Parent)
	if call == nil || !ast.IsCallExpression(call) && !ast.IsNewExpression(call) {
		return true
	}
	sig := c.GetResolvedSignature(call)
	// Non-generic object properties supply independent contextual types.
	// An excess sibling cannot invalidate an explicitly declared callback.
	return sig != nil && (sig.Target() == nil || len(sig.Target().TypeParameters()) == 0 || consistentArguments(c, call, sig))
}

func openOperand(t *checker.Type) bool {
	if t.IsUnion() || t.IsIntersection() {
		return slices.ContainsFunc(t.Types(), openOperand)
	}
	return t.Flags()&checker.TypeFlagsInstantiable != 0
}

// +spec=Map the selected symbol back to its source, including instantiated
// signatures. A union with distinct declarations has no single target.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func sourceMember(c *checker.Checker, t *checker.Type, recv *ast.Node, roots []*ast.Symbol) (pkg.ReceiverType, bool) {
	if len(roots) == 0 {
		return pkg.ReceiverType{}, false
	}
	if len(roots) == 1 && len(roots[0].Declarations()) > 1 {
		if body := OverloadImplementation(roots[0]); body != nil {
			return sourceMemberDeclaration(c, t, recv, body)
		}
		return pkg.ReceiverType{}, false
	}
	var d *ast.Node
	for _, root := range roots {
		if len(root.Declarations()) != 1 || root.Flags()&ast.SymbolFlagsOptional != 0 || d != nil && d != root.Declarations()[0] {
			return pkg.ReceiverType{}, false
		}
		d = root.Declarations()[0]
	}
	return sourceMemberDeclaration(c, t, recv, d)
}

func sourceMemberDeclaration(c *checker.Checker, t *checker.Type, recv, d *ast.Node) (pkg.ReceiverType, bool) {
	if t.IsIntersection() && ast.IsClassDeclaration(d.Parent) && slices.ContainsFunc(t.Types(), func(part *checker.Type) bool { return part.Flags()&checker.TypeFlagsPrimitive != 0 }) {
		return pkg.ReceiverType{}, false
	}
	if !stableReceiver(c, t, recv) {
		return pkg.ReceiverType{}, false
	}
	switch d.Kind {
	case ast.KindParameter:
		if !ast.IsParameterPropertyDeclaration(d, d.Parent) {
			return pkg.ReceiverType{}, false
		}
	case ast.KindMethodDeclaration, ast.KindMethodSignature, ast.KindPropertyDeclaration, ast.KindPropertySignature,
		ast.KindPropertyAssignment, ast.KindShorthandPropertyAssignment, ast.KindGetAccessor, ast.KindSetAccessor, ast.KindEnumMember:
	default:
		return pkg.ReceiverType{}, false
	}
	if d.Name() == nil {
		return pkg.ReceiverType{}, false
	}
	if _, ok := ast.TryGetTextOfPropertyName(d.Name()); !ok {
		return pkg.ReceiverType{}, false
	}
	proof := pkg.ReceiverType{Member: sourceName(d)}
	if proof.Member.Path == "" {
		return pkg.ReceiverType{}, false
	}
	if class := c.GetApparentType(t).Symbol(); class != nil && len(class.Declarations()) == 1 {
		decl := class.Declarations()[0]
		if ast.IsClassDeclaration(decl) && decl.Name() != nil {
			proof.Class = sourceName(decl)
		}
	}
	return proof, true
}

// A copied call result still depends on the callee that produced it. Cache
// the SDK initializer chain in this Program only. A nil origin cuts a cycle.
type receiverOrigins struct {
	signatureFiles    map[string]bool
	copies            map[*ast.Node]receiverOrigin
	results           map[*ast.Node]pkg.Location
	dependencyResults map[*ast.Node]bool
}

type receiverOrigin struct {
	node  *ast.Node
	mixed bool // a const on this path shares its symbol with a type declaration
}

// Resolve each alias before discarding its identity: a type-only re-export can
// resolve to a class or function without providing its runtime value here.
func runtimeTarget(c *checker.Checker, s *ast.Symbol) *ast.Symbol {
	if s != nil && s.Flags()&ast.SymbolFlagsAlias != 0 {
		target := c.GetAliasedSymbol(s)
		if len(s.Declarations()) != 1 || c.GetTypeOnlyAliasDeclaration(s) != nil || HasBindingError(ast.GetSourceFileOfNode(s.Declarations()[0]), s.Declarations()[0]) {
			return nil
		}
		return target
	}
	return s
}

func (origins receiverOrigins) origin(ctx context.Context, c *checker.Checker, expr *ast.Node) receiverOrigin {
	var copies []*ast.Node
	out := receiverOrigin{node: ast.SkipParentheses(expr)}
	for ast.IsIdentifier(out.node) {
		if ctx.Err() != nil {
			return receiverOrigin{}
		}
		id := out.node
		if cached, ok := origins.copies[id]; ok {
			out = cached
			break
		}
		s := c.GetSymbolAtLocation(id)
		if s == nil {
			// A partial initializer can still have a checked local annotation.
			// Keep its operand; a mixed declaration still needs a constructor.
			break
		}
		s = runtimeTarget(c, s)
		if s == nil {
			out.node = nil
			break
		}
		d := uniqueValueDeclaration(s)
		mixed := len(s.Declarations()) > 1 && s.Flags()&ast.SymbolFlagsVariable != 0
		origins.copies[id] = receiverOrigin{mixed: mixed}
		copies = append(copies, id)
		// A mutable local's initializer cannot identify the current value.
		if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Initializer() == nil {
			if mixed {
				out.node = nil
			}
			break
		}
		out.node = ast.SkipParentheses(d.Initializer())
	}
	for _, id := range slices.Backward(copies) {
		out.mixed = out.mixed || origins.copies[id].mixed
		origins.copies[id] = out
	}
	return out
}

// A recovered factory signature can retain a class from an erased value, or
// from a structurally compatible annotation. For a mixed declaration, check
// the constructor of the returned value against the SDK's selected class.
func (origins receiverOrigins) constructedClass(ctx context.Context, c *checker.Checker, expr *ast.Node) pkg.Location {
	if expr != nil {
		origin := origins.origin(ctx, c, expr).node
		if origin != nil && ast.IsNewExpression(origin) {
			ctor := origins.origin(ctx, c, origin.Expression()).node
			if ctor != nil && ast.IsIdentifier(ctor) {
				if d := uniqueValueDeclaration(runtimeTarget(c, c.GetSymbolAtLocation(ctor))); d != nil && ast.IsClassDeclaration(d) && d.Name() != nil {
					return sourceName(d)
				}
			}
		}
	}
	return pkg.Location{}
}

func singleReturn(fn *ast.Node) *ast.Node {
	body := fn.Body()
	if body == nil || !ast.IsBlock(body) {
		return body
	}
	var ret *ast.Node
	multiple := ast.ForEachReturnStatement(body, func(n *ast.Node) bool {
		if ret != nil {
			return true
		}
		ret = n
		return false
	})
	if multiple || ret == nil {
		return nil
	}
	return ret.Expression()
}

func (origins receiverOrigins) returnedClass(ctx context.Context, c *checker.Checker, fn *ast.Node) pkg.Location {
	if cls, ok := origins.results[fn]; ok {
		return cls
	}
	expr := singleReturn(fn)
	cls := origins.constructedClass(ctx, c, expr)
	origins.results[fn] = cls
	return cls
}

func (origins receiverOrigins) factoryProof(ctx context.Context, c *checker.Checker, recv *ast.Node, proof pkg.ReceiverType) (pkg.ReceiverType, bool) {
	origin := origins.origin(ctx, c, recv)
	call := origin.node
	if call == nil || ast.IsNewExpression(call) && conflictingReceiver(c, call) {
		return pkg.ReceiverType{}, false
	}
	if !ast.IsCallExpression(call) {
		return proof, !origin.mixed || proof.Class.Path != "" && origins.constructedClass(ctx, c, call) == proof.Class
	}
	callee := ast.SkipParentheses(call.Expression())
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() == nil || !consistentArguments(c, call, sig) || conflictingReceiver(c, callee) {
		return pkg.ReceiverType{}, false
	}
	if !ast.IsIdentifier(callee) {
		return proof, !origin.mixed
	}
	fn := sig.Declaration()
	value := origins.origin(ctx, c, callee)
	mixed := origin.mixed || value.mixed
	if value.node == nil || mixed && (proof.Class.Path == "" || origins.returnedClass(ctx, c, fn) != proof.Class) {
		return pkg.ReceiverType{}, false
	}
	if !mixed && summaryIdentity(c, sig, origins.signatureFiles) {
		return proof, true
	}
	if !mixed && (resultContract(c, value.node, fn) || indexedContract(c, callee, fn) || fallbackContract(c, value.node, sig)) {
		return proof, true
	}
	if ast.IsFunctionExpressionOrArrowFunction(fn) {
		decl := fn.Parent
		if !ast.IsVariableDeclaration(decl) || !ast.IsVarConst(decl) || decl.Initializer() != fn || !ast.IsIdentifier(decl.Name()) {
			return pkg.ReceiverType{}, false
		}
		fn = decl
	} else if !ast.IsFunctionDeclaration(fn) || fn.Name() == nil {
		return pkg.ReceiverType{}, false
	}
	proof.Function = sourceName(fn)
	if proof.Function.Path == "" {
		return pkg.ReceiverType{}, false
	}
	proof.CalleeEndByte = call.Expression().End()
	return proof, true
}

// Both sides of an immutable nullish fallback must agree on the
// result. This proves a type at the use, never either actual dispatch.
func fallbackContract(c *checker.Checker, value *ast.Node, sig *checker.Signature) bool {
	if !ast.IsNullishCoalesce(value) {
		return false
	}
	x := value.AsBinaryExpression()
	for _, n := range []*ast.Node{x.Left, x.Right} {
		if conflictingReceiver(c, n) {
			return false
		}
		sigs := c.GetCallSignatures(c.GetNonNullableType(c.GetTypeAtLocation(n)))
		if len(sigs) != 1 || c.GetReturnTypeOfSignature(sigs[0]) != c.GetReturnTypeOfSignature(sig) {
			return false
		}
	}
	return true
}

// An explicitly indexed method type is a return contract, not a
// dispatch target. A copied initializer must implement that signature.
func indexedContract(c *checker.Checker, callee, fn *ast.Node) bool {
	d := uniqueValueDeclaration(c.GetSymbolAtLocation(callee))
	if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Type() == nil ||
		!ast.IsIndexedAccessTypeNode(d.Type()) || d.Initializer() == nil || conflictingReceiver(c, d.Initializer()) {
		return false
	}
	t := c.GetTypeFromTypeNode(d.Type())
	actual := c.GetTypeAtLocation(d.Initializer())
	if actual.Flags()&checker.TypeFlagsAnyOrUnknown != 0 || !c.IsTypeAssignableTo(actual, t) {
		return false
	}
	sigs := c.GetCallSignatures(t)
	return len(sigs) == 1 && sigs[0].Declaration() == fn && sourceName(fn).Path != ""
}

// +spec=A parameter supplies its declared result contract, independently
// of the callable that will execute. For a copied method each reaching
// expression must still select the signature's original declaration.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func resultContract(c *checker.Checker, n, fn *ast.Node) bool {
	n = ast.SkipParentheses(n)
	if ast.IsIdentifier(n) {
		s := c.GetSymbolAtLocation(n)
		d := uniqueValueDeclaration(s)
		if d == nil || !ast.IsParameterDeclaration(d) || conflictingReceiver(c, n) {
			return false
		}
		if d.Type() == nil && (d.Initializer() == nil || conflictingReceiver(c, d.Initializer())) {
			return false
		}
		sigs := c.GetCallSignatures(c.GetTypeAtLocation(n))
		return len(sigs) == 1 && sigs[0].Declaration() == fn
	}
	if !ast.IsMethodSignatureDeclaration(fn) && !ast.IsMethodDeclaration(fn) {
		return false
	}
	if ast.IsConditionalExpression(n) {
		branches := n.AsConditionalExpression()
		return resultContract(c, branches.WhenTrue, fn) && resultContract(c, branches.WhenFalse, fn)
	}
	base, key := MemberOperand(n)
	if base == nil || !ast.IsIdentifier(base) || conflictingReceiver(c, n) {
		return false
	}
	owner := uniqueValueDeclaration(c.GetSymbolAtLocation(base))
	if owner == nil || !ast.IsParameterDeclaration(owner) && !(ast.IsVariableDeclaration(owner) && ast.IsVarConst(owner)) {
		return false
	}
	s := c.GetSymbolAtLocation(key)
	if s == nil || s.Flags()&ast.SymbolFlagsOptional != 0 {
		return false
	}
	roots := c.GetRootSymbols(s)
	return len(roots) == 1 && len(roots[0].Declarations()) == 1 && roots[0].Declarations()[0] == fn && sourceName(fn).Path != ""
}

// +why=Structural compatibility can collapse distinct class symbols to
// one inferred T. That is insufficient evidence for a declaration edge.
// The SDK still owns substitution and assignability.
func consistentArguments(c *checker.Checker, call *ast.Node, resolved *checker.Signature) bool {
	args := call.Arguments()
	if len(args) < resolved.MinArgumentCount() || !resolved.HasRestParameter() && len(args) > len(resolved.Parameters()) {
		return false
	}
	declared := resolved.Target()
	seen := map[*checker.Type]*ast.Symbol{}
	for i, arg := range args {
		if ast.IsSpreadElement(arg) {
			return false
		}
		got := c.GetTypeAtLocation(arg)
		if !c.IsTypeAssignableTo(got, c.GetTypeAtPosition(resolved, i)) {
			return false
		}
		if declared == nil || len(call.TypeArguments()) != 0 {
			continue
		}
		param := c.GetTypeAtPosition(declared, i)
		if !matchingClass(seen, param, got) {
			return false
		}
		value := ast.SkipParentheses(arg)
		if param.IsTypeParameter() || !(ast.IsObjectLiteralExpression(value) || ast.IsIdentifier(value)) {
			continue
		}
		for _, component := range param.Distributed() {
			if !consistentFields(c, seen, component, got, value) {
				return false
			}
		}
	}
	return true
}

// An optional source may be omitted by a fresh literal. Unknown
// computed keys or an aliased partial value cannot prove that omission.
func consistentFields(c *checker.Checker, seen map[*checker.Type]*ast.Symbol, param, got *checker.Type, value *ast.Node) bool {
	if param.IsTypeParameter() || param.Flags()&checker.TypeFlagsObject == 0 && !param.IsIntersection() || c.IsArrayType(param) {
		return true
	}
	for _, field := range c.GetPropertiesOfType(param) {
		input := c.GetTypeOfPropertyOfType(param, field.Name())
		if input == nil {
			continue
		}
		actual := c.GetTypeOfPropertyOfType(got, field.Name())
		if field.Flags()&ast.SymbolFlagsOptional != 0 {
			for _, part := range input.Distributed() {
				if !part.IsTypeParameter() {
					continue
				}
				if actual != nil {
					if !matchingClass(seen, part, actual) {
						return false
					}
					continue
				}
				if ast.IsIdentifier(value) {
					d := uniqueValueDeclaration(c.GetSymbolAtLocation(value))
					if d != nil && ast.IsVariableDeclaration(d) && d.Type() == nil && d.Initializer() != nil && ast.IsObjectLiteralExpression(d.Initializer()) {
						return false
					}
				} else if len(c.GetIndexInfosOfType(got)) != 0 {
					return false
				}
			}
		}
		if actual == nil || !ast.IsObjectLiteralExpression(value) {
			continue
		}
		if !matchingClass(seen, input, actual) {
			return false
		}
		if input.IsTypeParameter() {
			continue
		}
		fns, callbacks := c.GetCallSignatures(input), c.GetCallSignatures(actual)
		if len(fns) == 1 && len(callbacks) == 1 && !matchingClass(seen, c.GetReturnTypeOfSignature(fns[0]), c.GetReturnTypeOfSignature(callbacks[0])) {
			return false
		}
	}
	return true
}

// Track only identity conflicts on SDK-selected type parameter slots.
// No inferred types or substitutions are produced here.
func matchingClass(seen map[*checker.Type]*ast.Symbol, param, got *checker.Type) bool {
	if !param.IsTypeParameter() || !got.IsClass() {
		return true
	}
	if prev := seen[param]; prev != nil && prev != got.Symbol() {
		return false
	}
	seen[param] = got.Symbol()
	return true
}

// Mirrors the SDK's private isErrorType. Explicit unknown and any
// are usable input slots, an unresolved type reference is not.
func recoveredType(c *checker.Checker, t *checker.Type) bool {
	return t != nil && (t == c.GetErrorType() || t.Flags()&checker.TypeFlagsAny != 0 && t.Alias() != nil)
}

func ambientTypeValue(sym *ast.Symbol, value *ast.Node) bool {
	file := ast.GetSourceFileOfNode(value)
	if file == nil || !file.IsDeclarationFile || !strings.HasPrefix(file.FileName().AsString(), "/node_modules/") || len(sym.Declarations()) != 2 || value.Type() == nil {
		return false
	}
	for _, d := range sym.Declarations() {
		if d != value && (!ast.IsTypeAliasDeclaration(d) || ast.GetSourceFileOfNode(d) != file) {
			return false
		}
	}
	return true
}

// A join result does not require the element type of an inferred
// array, but a missing annotation is not a valid source of that result.
func explicitElementError(c *checker.Checker, call *ast.Node) bool {
	base, name := MemberOperand(call.Expression())
	if base == nil || !ast.IsIdentifier(base) || !bundledSymbol(c.GetSymbolAtLocation(name)) {
		return false
	}
	s := c.GetSymbolAtLocation(base)
	d := uniqueValueDeclaration(s)
	return d != nil && (ast.IsParameterDeclaration(d) || ast.IsVariableDeclaration(d)) && d.Type() != nil && recoveredType(c, c.GetElementTypeOfArrayType(c.GetTypeAtLocation(base)))
}

func invalidConstruction(c *checker.Checker, n *ast.Node) bool {
	sig := c.GetResolvedSignature(n)
	if sig == nil || !consistentArguments(c, n, sig) {
		return true
	}
	d := sig.Declaration()
	if d == nil {
		return len(n.Arguments()) != 0
	}
	if ast.IsConstructorDeclaration(d) && d.Body() == nil && !ast.GetSourceFileOfNode(d).IsDeclarationFile {
		return true
	}
	return false
}

// +why=Checker recovery can select the first of incompatible declarations.
// Reject merged properties and binding failures on the receiver chain only.
func conflictingReceiver(c *checker.Checker, recv *ast.Node) bool {
	direct := ast.SkipParentheses(recv)
	for {
		if ast.IsParenthesizedExpression(recv) || ast.IsNonNullExpression(recv) {
			recv = recv.Expression()
			continue
		}
		if ast.IsNewExpression(recv) {
			return invalidConstruction(c, recv) || conflictingReceiver(c, recv.Expression())
		}
		if ast.IsCallExpression(recv) {
			// A chained member depends on this invocation even when the
			// outermost receiver is a subscript, such as xs.map<T>()[0].
			sig := c.GetResolvedSignature(recv)
			if sig != nil && len(recv.Arguments()) < sig.MinArgumentCount() {
				return true
			}
			if base, key := MemberOperand(recv.Expression()); base != nil && bundledSymbol(c.GetSymbolAtLocation(key)) {
				elem := c.GetElementTypeOfArrayType(c.GetTypeAtLocation(base))
				if recoveredType(c, elem) {
					// An independent mapper produces its own result type.
					// Filtering still requires a sound input element.
					if mapperSignature(c, sig) == nil || len(recv.Arguments()) == 0 {
						return true
					}
					fn := ast.SkipParentheses(recv.Arguments()[0])
					return !ast.IsFunctionExpressionOrArrowFunction(fn) || len(fn.Parameters()) != 0
				}
			}
			return false
		}
		if ast.IsElementAccessExpression(recv) {
			key := ast.SkipParentheses(recv.AsElementAccessExpression().ArgumentExpression)
			if !validIndexKey(c, recv) || ast.IsCallExpression(key) && explicitElementError(c, key) {
				return true
			}
			recv = recv.Expression()
			continue
		}
		name := recv
		if ast.IsPropertyAccessExpression(recv) {
			name = recv.Name()
		} else if !ast.IsIdentifier(recv) {
			return false
		}
		sym := runtimeTarget(c, c.GetSymbolAtLocation(name))
		if sym == nil && ast.IsPropertyAccessExpression(recv) {
			if owner := literalThis(c, recv.Expression()); owner != nil {
				sym = c.GetPropertyOfType(owner, name.Text())
			}
		}
		if sym == nil {
			if ast.IsPropertyAccessExpression(recv) && indexedRead(c, c.GetTypeAtLocation(recv.Expression()), name, nil) {
				recv = recv.Expression()
				continue
			}
			return true
		}
		for _, root := range c.GetRootSymbols(sym) {
			if len(root.Declarations()) > 1 && root.Flags()&(ast.SymbolFlagsProperty|ast.SymbolFlagsVariable) != 0 && !bundledSymbol(root) && !sameAmbientVariable(c, root) {
				d := uniqueValueDeclaration(root)
				// A .d.ts type alias and its single ambient const occupy independent
				// spaces. A constructor may use the value without an initializer.
				if name != direct || d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Initializer() == nil && !ambientTypeValue(root, d) {
					return true
				}
			}
			for _, d := range root.Declarations() {
				file := ast.GetSourceFileOfNode(d)
				if file == nil || HasBindingError(file, d) || unstableQuery(c, d.Type()) {
					return true
				}
			}
		}
		if name == recv {
			return false
		}
		recv = recv.AsPropertyAccessExpression().Expression
	}
}

// +spec=A type query may refer to an erased alias. An imported mutable
// value or an overloaded signature cannot identify one stable origin.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func unstableQuery(c *checker.Checker, annotation *ast.Node) bool {
	if annotation == nil {
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(n *ast.Node) bool {
		if ast.IsTypeQueryNode(n) {
			if len(c.GetCallSignatures(c.GetTypeAtLocation(n))) > 1 {
				return true
			}
			for part := n.AsTypeQueryNode().ExprName; ; part = part.AsQualifiedName().Left {
				if symbol := c.GetSymbolAtLocation(part); symbol != nil {
					d := c.SkipAlias(symbol).ValueDeclaration()
					if d != nil && ast.IsVariableDeclaration(d) && !ast.IsVarConst(d) &&
						ast.GetSourceFileOfNode(d) != ast.GetSourceFileOfNode(n) {
						return true
					}
				}
				if !ast.IsQualifiedName(part) {
					break
				}
			}
			return false
		}
		// Unrelated fields or function slots cannot invalidate the whole object.
		if ast.IsTypeLiteralNode(n) || ast.IsFunctionTypeNode(n) {
			return false
		}
		return n.ForEachChild(visit)
	}
	return visit(annotation)
}

// +spec=A co-declared type does not compete with a symbol's runtime value.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func uniqueValueDeclaration(sym *ast.Symbol) *ast.Node {
	if sym == nil || sym.ValueDeclaration() == nil {
		return nil
	}
	for _, d := range sym.Declarations() {
		if d != sym.ValueDeclaration() && ast.GetMeaningFromDeclaration(d)&ast.SemanticMeaningValue != 0 {
			return nil
		}
	}
	return sym.ValueDeclaration()
}
