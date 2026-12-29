package ecmascript

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Bind each approved import to its own declaration file in the
// current program. The SDK path map cannot express per-document scope.
// +link=component://docs/frontend/typescript.md#声明环境
func declarationProject(ctx context.Context, g *ir.Graph, paths []string, component pkg.Component, batch *tsprogram.Batch) (tsprogram.Project, error) {
	// Native declarations supply checker input only. Keep the same batch for
	// repository properties, projections and explicit per-import decisions.
	if project := component.TypeScriptLibrary; project != nil {
		return tsprogram.Project(*project), nil
	}
	var project tsprogram.Project
	d := component.TypeScriptDeclarations
	if d == nil || len(d.Modules)+len(d.Globals) == 0 {
		return project, nil
	}
	wanted := map[string]map[string]bool{}
	var maxSource int
	uses := map[string][]ir.SourceLocation{}
	// A forwarded type can be referenced from a later barrel. Project it
	// only if all possible consumers share this declaration environment.
	shared := !slices.ContainsFunc(paths, func(path string) bool { return Environment(g.Scope.Files[path], d).Modules == nil })
	globals := map[string]bool{}
	globalUses := map[string][]ir.SourceLocation{}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return project, err
		}
		f := g.Scope.Files[path]
		external := g.Scope.Resolution.External[path]
		maxSource = max(maxSource, len(f.Source))
		env := Environment(f, d)
		if len(env.Globals) != 0 && external != nil {
			bind := func(name string, at ir.Span) {
				if at.Start < 0 || at.End > len(f.Source) || at.Start >= at.End || string(f.Source[at.Start:at.End]) != name {
					return
				}
				globals[name] = true
				globalUses[name] = append(globalUses[name], ir.SourceLocation{Path: path, Span: at})
			}
			// A summary may contain only the direct call slot. Such a binding
			// supplies a call signature, but cannot license a standalone read.
			for _, call := range f.Calls {
				b := env.Globals[call.Name]
				if b.Value != "" || b.Call == "" || call.Blocked || call.Receiver != "" || call.CalleeExpression.End != 0 {
					continue
				}
				// Tagged templates share the call index but do not carry a
				// positional argument list, even for a zero-argument call.
				if f.Values == nil {
					continue
				}
				if _, ordinary := f.Values.Arguments[call.Span]; !ordinary {
					continue
				}
				if len(f.Lexical.LookupIn(call.Name, call.NameSpan, ir.ValueSpace)) == 0 && module.ExternalValue(g.Scope.Resolution, f, call.Name, "", call.NameSpan).Call != "" {
					bind(call.Name, call.NameSpan)
				}
			}
			for _, r := range f.References {
				if r.Member {
					continue
				}
				name := r.Name
				if _, ok := d.Globals[name]; !ok {
					continue
				}
				if len(f.Lexical.LookupIn(name, r.Span, r.Space())) != 0 {
					continue
				}
				if external.ReferenceOrigin(r, false) == pkg.OriginExternal {
					bind(name, r.Span)
				}
			}
		}
		for i, imp := range f.Imports {
			spec := imp.Path
			if env.Modules[spec] == nil || external == nil || !external.Import(i) || strings.Contains(spec, "*") {
				continue
			}
			if _, explicit := g.Scope.Resolution.Import(f, imp); explicit || imp.Form == ir.FormDynamic || slices.ContainsFunc(imp.Bindings, func(b ir.ImportBinding) bool {
				return b.ReExport && (!shared || !b.TypeOnly || b.Form == ir.FormWildcard || b.Form == ir.FormNamespace)
			}) {
				continue
			}
			uses[spec] = append(uses[spec], ir.SourceLocation{Path: path, Span: imp.Span})
			if wanted[spec] == nil {
				wanted[spec] = map[string]bool{}
			}
			for _, b := range imp.Bindings {
				if b.Form != ir.FormNamespace {
					wanted[spec][b.Name] = wanted[spec][b.Name] || !b.TypeOnly
				}
			}
		}
	}
	// A private module supplies the approved ambient names. Keep opaque
	// type IDs and helper declarations out of the global scope.
	if len(globals) > 0 {
		wanted[""] = globals
	}
	for _, spec := range slices.Sorted(maps.Keys(wanted)) {
		m := summaryModule{ids: map[string]string{}, types: d.Types, maxSource: maxSource}
		for i, name := range slices.Sorted(maps.Keys(wanted[spec])) {
			b := d.Modules[spec][name]
			slot := "V" + strconv.Itoa(i)
			ambient := spec == ""
			if ambient {
				if !summaryGlobal(name) {
					continue
				}
				b = d.Globals[name]
				slot = name
			}
			if err := g.Values.Charge(1 + len(b.Parameters)); err != nil {
				return project, err
			}
			if err := m.chargeSignatures(g, b.Overloads); err != nil {
				return project, err
			}
			for _, id := range []string{b.Type, b.Construct} {
				if err := g.Values.Charge(m.arity(id)); err != nil {
					return project, err
				}
			}
			if !m.binding(slot, b, wanted[spec][name], ambient) {
				continue
			}
			if ambient {
				for _, site := range globalUses[name] {
					if err := g.Values.Charge(1); err != nil {
						return project, err
					}
					batch.Queries.BindGlobal(site.Path, site.Span.Start, site.Span.End, name)
				}
			} else {
				m.WriteString("export {" + slot + " as " + quotedName(name) + "};\n")
			}
		}
		if m.Len() == 0 {
			continue
		}
		// Only referenced IDs enter the queue. Register each before following
		// its members, so cycles have a single private name.
		for i := 0; i < len(m.pending); i++ {
			if err := ctx.Err(); err != nil {
				return project, err
			}
			id := m.pending[i]
			shape := d.Types[id]
			if err := g.Values.Charge(1 + len(shape.Properties) + len(shape.OptionalProperties) + len(shape.Methods) + m.arity(id)); err != nil {
				return project, err
			}
			if err := g.Values.Charge(len(shape.Variants)); err != nil {
				return project, err
			}
			for _, params := range shape.Parameters {
				if err := g.Values.Charge(len(params)); err != nil {
					return project, err
				}
			}
			for _, group := range shape.Overloads {
				if err := m.chargeSignatures(g, group); err != nil {
					return project, err
				}
			}
			m.declare(id, shape)
		}
		if project.Files == nil {
			project.Files = map[string]string{}
		}
		file := ".codegraph/" + strconv.Itoa(len(project.Files)) + ".d.ts"
		if spec == "" {
			file = tsprogram.GlobalSummaryFile
		}
		project.Files[file] = m.String()
		if m.hasSignatures {
			if batch.Queries.SignatureFiles == nil {
				batch.Queries.SignatureFiles = map[string]bool{}
			}
			batch.Queries.SignatureFiles["/node_modules/"+file] = true
		}
		if len(m.ids) > 0 {
			if batch.SummaryTypes == nil {
				batch.SummaryTypes = map[string]map[string]string{}
			}
			names := make(map[string]string, len(m.ids))
			for id, name := range m.ids {
				names[name] = id
			}
			batch.SummaryTypes["/node_modules/"+file] = names
		}
		if len(m.projected) > 0 {
			if batch.Queries.ReceiverSlots == nil {
				batch.Queries.ReceiverSlots = map[string]map[int]bool{}
			}
			batch.Queries.ReceiverSlots["/node_modules/"+file] = m.projected
		}
		if spec == "" {
			project.Roots = append(project.Roots, file)
		} else {
			for _, use := range uses[spec] {
				batch.Queries.BindSummary(use.Path, use.Span.End, spec, file)
			}
		}
	}
	return project, nil
}

type summaryModule struct {
	strings.Builder
	ids           map[string]string
	pending       []string
	types         map[string]pkg.DeclarationMembers
	maxSource     int
	projected     map[int]bool
	hasSignatures bool
}

func quotedName(name string) string {
	encoded, _ := json.Marshal(name)
	return string(encoded)
}

func (m *summaryModule) ref(ref string) string {
	t := declarationType(ref)
	raw, _, _ := splitDeclarationType(ref)
	result := "unknown"
	if len(t.Operands) > 0 {
		// declarationType validates the application against SDK library
		// models. Retain the readonly spelling from the validated input.
		kind, _, _ := strings.Cut(raw, "<")
		var args []string
		for _, arg := range t.Operands {
			args = append(args, m.atom(arg))
		}
		result = kind + "<" + strings.Join(args, ",") + ">"
	} else {
		base := t
		base.Layers = nil
		result = m.atom(base)
	}
	if len(t.Layers) > 0 {
		switch t.Layers[0] {
		case ir.ArrayLayer:
			result += "[]"
		case ir.PromiseLayer:
			result = "Promise<" + result + ">"
		}
	}
	if t.Nullable {
		result += " | null | undefined"
	}
	return result
}

func (m *summaryModule) atom(t ir.Type) string {
	switch t.Intrinsic {
	case ir.String, ir.Boolean, ir.Number:
		return string(t.Intrinsic)
	}
	id := t.DeclarationID()
	if id == "" {
		return "unknown"
	}
	if m.ids[id] == "" {
		m.ids[id] = "__cgT" + strconv.Itoa(len(m.pending))
		m.pending = append(m.pending, id)
	}
	return m.ids[id]
}

func summaryGlobal(name string) bool {
	return name != "" && !strings.HasPrefix(name, "__cg") && standard().globals[name] == 0 && scanner.IsIdentifierText(name, core.LanguageVariantStandard) && scanner.StringToToken(name) == ast.KindUnknown
}

// An unambiguous result without parameter metadata carries no arity
// constraint. Only the checker can select an overload from declarations.
func (m *summaryModule) binding(slot string, b pkg.DeclarationBinding, value, ambient bool) bool {
	if b.Namespace {
		return false
	}
	var body string
	if b.Type != "" && b.Type != "?" {
		params, args := m.generics(b.Type)
		body = "type " + slot + params + " = " + m.ref(b.Type) + args + ";\n"
	}
	if value {
		var results []string
		if len(b.Parameters) == 0 && !b.IndexedResult {
			if group := m.signatures("", b.Overloads); group != "" {
				results = append(results, "{ "+group+" }")
			}
		}
		if b.IndexedResult && len(b.Overloads) == 0 && len(b.Parameters) == 0 && indexedCarrier(m.types[b.Call]) {
			results = append(results, "{ <T,K extends keyof T>(owner:T,key:K): "+m.ref(b.Call)+"<T[K]> }")
		}
		if b.Call != "" && !b.IndexedResult && len(b.Overloads) == 0 && (b.Call != "?" || b.Parameters != nil) {
			results = append(results, "{ "+m.parameters(b.Parameters, false)+": "+m.ref(b.Call)+" }")
		}
		if b.Construct != "" && b.Construct != "?" {
			params, args := m.generics(b.Construct)
			results = append(results, "{ new "+params+"(...args: unknown[]): "+m.ref(b.Construct)+args+" }")
		}
		if b.Value != "" && b.Value != "?" {
			results = append(results, "("+m.ref(b.Value)+")")
		}
		if len(results) > 0 {
			if !ambient {
				body += "declare "
			}
			body += "const " + slot + ": " + strings.Join(results, " & ") + ";\n"
		}
	}
	if body == "" {
		return false
	}
	if ambient {
		body = "export {}; declare global {\n" + body + "}\n"
	}
	m.WriteString(body)
	return true
}

// The summary does not preserve arbitrary generic constraints or rest
// parameter types. Never omit just one alternative from an overload set.
func (m *summaryModule) supports(sigs []pkg.DeclarationSignature) bool {
	if len(sigs) == 0 {
		return false
	}
	for _, s := range sigs {
		if s.Max < 0 || s.Max > m.maxSource {
			return false
		}
		if s.TypeParameter != 0 && (len(sigs) != 1 || s.TypeParameter != 1 || len(s.Options) > 0 || s.Identity && (s.Min != 1 || s.Max != 1)) {
			return false
		}
	}
	return len(sigs) > 1 || sigs[0].TypeParameter != 0
}

func (m *summaryModule) chargeSignatures(g *ir.Graph, sigs []pkg.DeclarationSignature) error {
	if !m.supports(sigs) {
		return nil
	}
	for _, s := range sigs {
		if err := g.Values.Charge(1 + s.Max + len(s.Options)); err != nil {
			return err
		}
	}
	return nil
}

// +spec=Preserve the recorded arity, singleton option fields and result
// slots in declaration order. Unrecorded parameter types are unknown.
// The SDK owns selection and instantiation. Its result needs a separate
// conflict check before it can supply a repository dependency.
// +link=component://docs/frontend/typescript.md#声明环境
func (m *summaryModule) signatures(name string, sigs []pkg.DeclarationSignature) string {
	if !m.supports(sigs) {
		return ""
	}
	m.hasSignatures = true
	var out strings.Builder
	for _, s := range sigs {
		result := m.ref(s.Result)
		if s.Result == "this" {
			result = "this"
		}
		prefix := name
		if s.TypeParameter == 1 {
			prefix += "<T=unknown>"
			result = "T"
		}
		options := map[int][]string{}
		for _, o := range s.Options {
			key := quotedName(o.Property)
			if !o.Required {
				key += "?"
			}
			value := quotedName(o.Value)
			if o.Kind == "boolean" && (o.Value == "true" || o.Value == "false") {
				value = o.Value
			}
			options[o.Argument] = append(options[o.Argument], key+": "+value)
		}
		args := make([]string, s.Max)
		for i := range args {
			param := "p" + strconv.Itoa(i)
			if i >= s.Min {
				param += "?"
			}
			typ := "unknown"
			if s.Identity {
				typ = "T"
			}
			if fields := options[i]; len(fields) > 0 {
				// Supply a literal context even for a field constrained only by
				// another signature. The SDK otherwise widens "raw" to string and
				// loses the conflicting alternative (isLiteralOfContextualType).
				typ = "{ [key:string]:boolean | (string & {}) | \"\" | undefined; " + strings.Join(fields, "; ") + " }"
			}
			args[i] = param + ": " + typ
		}
		out.WriteString(prefix + "(" + strings.Join(args, ", ") + "): " + result + ";\n")
	}
	return out.String()
}

// Only a declared, single-parameter carrier can represent the selected
// member signature. Multiple slots and unions have no such agreement.
func indexedCarrier(shape pkg.DeclarationMembers) bool {
	if len(shape.Variants) != 0 || len(shape.ReceiverResults) != 0 {
		return false
	}
	for name, params := range shape.Parameters {
		if shape.Methods[name] == "" || len(shape.Overloads[name]) > 0 {
			continue
		}
		if slices.ContainsFunc(params, func(p pkg.DeclarationParameter) bool { return p.ReceiverArgument }) {
			return true
		}
	}
	return false
}

// A sparse, one-based receiver slot can be much larger than the entire
// snapshot. Never allocate placeholders for an index no input can supply.
func (m *summaryModule) arity(id string) int {
	if indexedCarrier(m.types[id]) {
		return 1
	}
	n := 0
	for _, p := range m.types[id].ReceiverResults {
		if p.TypeParameter <= m.maxSource {
			n = max(n, p.TypeParameter)
		}
	}
	return n
}

func (m *summaryModule) generics(id string) (string, string) {
	n := m.arity(id)
	if n == 0 {
		return "", ""
	}
	names := make([]string, n)
	for i := range names {
		names[i] = "P" + strconv.Itoa(i+1)
	}
	args := "<" + strings.Join(names, ",") + ">"
	return "<" + strings.Join(names, "=unknown,") + "=unknown>", args
}

// +spec=Receiver projections name the receiver's own parameter, independent
// of method type arguments. The SDK instantiates it at the actual use.
// +link=component://docs/frontend/typescript.md#声明环境
func (m *summaryModule) member(ref string, p pkg.DeclarationProjection) string {
	if p.TypeParameter == 0 || p.TypeParameter > m.maxSource {
		return m.ref(ref)
	}
	_, layer, nullable := splitDeclarationType(ref)
	result := "P" + strconv.Itoa(p.TypeParameter)
	switch layer {
	case ir.PromiseLayer:
		result = "Promise<" + result + ">"
	case ir.ArrayLayer:
		result += "[]"
	}
	if nullable || p.Nullable {
		result += " | null | undefined"
	}
	return result
}

func (m *summaryModule) parameters(params []pkg.DeclarationParameter, indexed bool) string {
	if params == nil {
		return "(...args: unknown[])"
	}
	args := make([]string, len(params))
	for i, p := range params {
		t := "unknown"
		if !p.ReceiverArgument {
			t = m.ref(p.Type)
		} else if indexed {
			t = "P1"
		}
		if p.Nullable {
			t += " | null | undefined"
		}
		args[i] = "p" + strconv.Itoa(i) + ": " + t
	}
	return "(" + strings.Join(args, ", ") + ")"
}

func (m *summaryModule) declare(id string, shape pkg.DeclarationMembers) {
	if len(shape.Variants) > 0 {
		parts := make([]string, len(shape.Variants))
		for i, v := range shape.Variants {
			parts[i] = m.ref(v)
		}
		m.WriteString("type " + m.ids[id] + " = " + strings.Join(parts, " | ") + ";\n")
		return
	}
	track := func(name string) {
		if p := shape.ReceiverResults[name]; p.TypeParameter > 0 && p.TypeParameter <= m.maxSource {
			if m.projected == nil {
				m.projected = map[int]bool{}
			}
			m.projected[m.Len()] = true
		}
	}
	indexed := indexedCarrier(shape)
	params, _ := m.generics(id)
	m.WriteString("interface " + m.ids[id] + params + " {\n")
	for _, name := range slices.Sorted(maps.Keys(shape.Properties)) {
		t := shape.Properties[name]
		result := m.member(t, shape.ReceiverResults[name])
		if lit, ok := shape.Literals[name]; ok {
			if t == "string" {
				result = quotedName(lit)
			} else if t == "boolean" && (lit == "true" || lit == "false") {
				result = lit
			}
		}
		track(name)
		m.WriteString(quotedName(name) + ": " + result + ";\n")
	}
	for _, name := range slices.Sorted(maps.Keys(shape.OptionalProperties)) {
		result := m.member(shape.OptionalProperties[name], shape.ReceiverResults[name])
		if args, callable := shape.Parameters[name]; callable {
			result = m.parameters(args, false) + " => " + result
		}
		track(name)
		m.WriteString(quotedName(name) + "?: " + result + ";\n")
	}
	for _, name := range slices.Sorted(maps.Keys(shape.Methods)) {
		if group := shape.Overloads[name]; len(group) > 0 {
			if len(shape.Parameters[name]) == 0 {
				m.WriteString(m.signatures(quotedName(name), group))
			}
			continue
		}
		result := "this"
		if shape.Methods[name] != "this" {
			result = m.member(shape.Methods[name], shape.ReceiverResults[name])
		}
		track(name)
		m.WriteString(quotedName(name) + m.parameters(shape.Parameters[name], indexed) + ": " + result + ";\n")
	}
	m.WriteString("}\n")
}
