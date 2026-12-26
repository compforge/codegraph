package ecmascript

import (
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript/tsprogram"
	"github.com/compforge/codegraph/pkg"
)

// CopyProject accepts only type evidence. Runtime sources must be admitted
// as Documents to participate in repository bindings.
// +link=component://docs/languages.md#声明环境
func CopyProject(src *pkg.TypeScriptProject, limit int) (*pkg.TypeScriptProject, int, error) {
	cost := len(src.Files) + len(src.Roots) + len(src.Paths)
	for _, targets := range src.Paths {
		cost += len(targets)
	}
	if cost > limit {
		return nil, 0, fmt.Errorf("%w: TypeScript project", pkg.ErrBuildBudget)
	}
	for name := range src.Files {
		if !fs.ValidPath(name) || strings.ContainsRune(name, '\\') ||
			(path.Base(name) != "package.json" && !declarationFile(name)) {
			return nil, 0, fmt.Errorf("invalid TypeScript declaration file %q", name)
		}
	}
	for _, name := range src.Roots {
		if _, ok := src.Files[name]; !ok || !declarationFile(name) {
			return nil, 0, fmt.Errorf("invalid TypeScript declaration root %q", name)
		}
	}
	out := pkg.TypeScriptProject(tsprogram.Project(*src).Clone())
	return &out, cost, nil
}

func declarationFile(name string) bool {
	return strings.HasSuffix(name, ".d.ts") || strings.HasSuffix(name, ".d.mts") || strings.HasSuffix(name, ".d.cts")
}

// CopyDeclarations validates and freezes the caller's declaration snapshot.
// Recursive types refer to IDs, so checking the finite inventory is sufficient.
func CopyDeclarations(src *pkg.TypeScriptDeclarations, limit int) (*pkg.TypeScriptDeclarations, error) {
	if src == nil {
		return nil, nil
	}
	if src.Root != "" && !fs.ValidPath(src.Root) {
		return nil, fmt.Errorf("invalid declaration root %q", src.Root)
	}
	signatureCost := func(sigs []pkg.DeclarationSignature) int {
		count := len(sigs)
		for _, sig := range sigs {
			count += len(sig.Options)
		}
		return count
	}
	count := len(src.Globals) + len(src.Modules) + len(src.Types)
	for _, b := range src.Globals {
		count += signatureCost(b.Overloads) + len(b.Parameters)
	}
	for _, exports := range src.Modules {
		count += len(exports)
		for _, b := range exports {
			count += signatureCost(b.Overloads) + len(b.Parameters)
		}
	}
	for _, shape := range src.Types {
		count += len(shape.Methods) + len(shape.Properties) + len(shape.OptionalProperties) + len(shape.Variants) + len(shape.Literals) + len(shape.ReceiverResults)
		for _, params := range shape.Parameters {
			count += len(params)
		}
		for _, sigs := range shape.Overloads {
			count += signatureCost(sigs)
		}
	}
	if count > limit {
		return nil, fmt.Errorf("%w: TypeScript declarations", pkg.ErrBuildBudget)
	}

	missing := func(t ir.Type) bool {
		id := t.DeclarationID()
		_, ok := src.Types[id]
		return id != "" && !ok
	}
	valid := func(ref string) bool {
		if ref == "?" {
			return true
		}
		t := declarationType(ref)
		t.Layers = nil
		count += len(t.Operands)
		return t.Known() && !missing(t) && !slices.ContainsFunc(t.Operands, missing)
	}
	validParameters := func(params []pkg.DeclarationParameter, method bool) bool {
		for _, param := range params {
			if !valid(param.Type) || param.ReceiverArgument && (!method || param.Type != "?" || param.Nullable) {
				return false
			}
		}
		return true
	}
	validSignatures := func(sigs []pkg.DeclarationSignature, method bool) bool {
		for _, sig := range sigs {
			if sig.Min < 0 || sig.Max != -1 && sig.Max < sig.Min || sig.TypeParameter < 0 || sig.Identity && (sig.TypeParameter == 0 || sig.Max != 1) {
				return false
			}
			if !valid(sig.Result) && !(method && sig.Result == "this") {
				return false
			}
			for _, option := range sig.Options {
				if option.Argument < 0 || option.Argument >= sig.Max || option.Property == "" {
					return false
				}
				if option.Kind != "string" && (option.Kind != "boolean" || option.Value != "true" && option.Value != "false") {
					return false
				}
			}
			if sig.TypeParameter != 0 && sig.Result != "?" {
				return false
			}
		}
		return true
	}
	bindings := func(names map[string]pkg.DeclarationBinding) error {
		for name, b := range names {
			if len(b.Overloads) > 0 {
				if b.Call != "?" || !validSignatures(b.Overloads, false) {
					return fmt.Errorf("invalid call signatures for %q", name)
				}
				b.Overloads = cloneSignatures(b.Overloads)
			}
			if b.IndexedResult {
				if _, ok := src.Types[b.Call]; !ok || len(b.Overloads) != 0 {
					return fmt.Errorf("invalid indexed result for %q", name)
				}
			}
			if len(b.Parameters) > 0 && (b.Call == "" || !validParameters(b.Parameters, false)) {
				return fmt.Errorf("invalid parameters for %q", name)
			}
			b.Parameters = slices.Clone(b.Parameters)
			names[name] = b
			for _, ref := range []string{b.Type, b.Value, b.Call, b.Construct} {
				if ref != "" && !valid(ref) {
					return fmt.Errorf("invalid declaration %q type %q", name, ref)
				}
			}
		}
		return nil
	}
	out := &pkg.TypeScriptDeclarations{Root: src.Root, Globals: maps.Clone(src.Globals), Modules: maps.Clone(src.Modules), Types: maps.Clone(src.Types)}
	if err := bindings(out.Globals); err != nil {
		return nil, err
	}
	for name, exports := range src.Modules {
		out.Modules[name] = maps.Clone(exports)
		if err := bindings(out.Modules[name]); err != nil {
			return nil, err
		}
	}
	for id, s := range src.Types {
		if strings.ContainsAny(id, "<>[]") {
			return nil, fmt.Errorf("invalid declaration ID %q", id)
		}
		switch id {
		case "", "this", "string", "number", "boolean", "?":
			return nil, fmt.Errorf("invalid declaration ID %q", id)
		}
		for i, members := range []map[string]string{s.Methods, s.Properties} {
			for key, ref := range members {
				if !valid(ref) && !(i == 0 && ref == "this") {
					return nil, fmt.Errorf("invalid member %s.%s type %q", id, key, ref)
				}
			}
		}
		for key, ref := range s.OptionalProperties {
			if !valid(ref) || s.Properties[key] != "" || s.Methods[key] != "" {
				return nil, fmt.Errorf("invalid optional property %s.%s type %q", id, key, ref)
			}
		}
		for name, projection := range s.ReceiverResults {
			ref := cmp.Or(s.Properties[name], s.OptionalProperties[name], s.Methods[name])
			if s.Properties[name] != "" && s.Methods[name] != "" {
				return nil, fmt.Errorf("ambiguous receiver result %s.%s", id, name)
			}
			base, _, _ := splitDeclarationType(ref)
			if projection.TypeParameter < 1 || base != "?" || len(s.Overloads[name]) != 0 {
				return nil, fmt.Errorf("invalid receiver result %s.%s", id, name)
			}
		}
		if len(s.Variants) == 1 {
			return nil, fmt.Errorf("incomplete union for %s", id)
		}
		seen := make(map[string]bool, len(s.Variants))
		for _, part := range s.Variants {
			if variant, ok := src.Types[part]; !ok || seen[part] || len(variant.Variants) != 0 {
				return nil, fmt.Errorf("invalid variant %q for %s", part, id)
			}
			seen[part] = true
		}
		for name, value := range s.Literals {
			kind := s.Properties[name]
			if kind != "string" && !(kind == "boolean" && (value == "true" || value == "false")) {
				return nil, fmt.Errorf("invalid literal for %s.%s", id, name)
			}
		}
		parameters := maps.Clone(s.Parameters)
		for name, params := range parameters {
			if params == nil || (s.Methods[name] == "" && s.OptionalProperties[name] == "") || !validParameters(params, s.Methods[name] != "") {
				return nil, fmt.Errorf("invalid parameters for %s.%s", id, name)
			}
			parameters[name] = slices.Clone(params)
		}
		sets := maps.Clone(s.Overloads)
		for name, sigs := range sets {
			if s.Methods[name] != "?" || len(sigs) == 0 || !validSignatures(sigs, true) {
				return nil, fmt.Errorf("invalid signatures for %s.%s", id, name)
			}
			sets[name] = cloneSignatures(sigs)
		}
		out.Types[id] = pkg.DeclarationMembers{
			ReceiverResults: maps.Clone(s.ReceiverResults), Variants: slices.Clone(s.Variants), Literals: maps.Clone(s.Literals),
			Methods: maps.Clone(s.Methods), Properties: maps.Clone(s.Properties),
			OptionalProperties: maps.Clone(s.OptionalProperties), Overloads: sets, Parameters: parameters,
		}
	}
	if count > limit {
		return nil, fmt.Errorf("%w: TypeScript declarations", pkg.ErrBuildBudget)
	}
	return out, nil
}

func cloneSignatures(sigs []pkg.DeclarationSignature) []pkg.DeclarationSignature {
	out := slices.Clone(sigs)
	for i := range out {
		out[i].Options = slices.Clone(out[i].Options)
	}
	return out
}
