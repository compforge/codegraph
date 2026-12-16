package golang

import (
	"context"
	"go/types"
	"strings"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
	canopy "m31labs.dev/canopy/pkg/facts"
)

type interfaceContract struct {
	owner   Ref
	methods []Ref
}

// +spec=`Only non-empty direct method sets are complete here. Embeddings and type terms require more than a local method comparison.`
// +link=component://docs/languages.md
func directContracts(f Facts) []interfaceContract {
	excluded := map[int]bool{}
	for _, h := range f.TypeRelations {
		excluded[h.Owner] = true
	}
	methods := map[int][]Ref{}
	for i, d := range f.Declarations {
		if d.Kind == "method" && d.Parent >= 0 && f.Declarations[d.Parent].Kind == "interface" {
			methods[d.Parent] = append(methods[d.Parent], semantic.DeclarationRef(f.Path, i))
		}
	}
	var out []interfaceContract
	for i, d := range f.Declarations {
		if d.Parent != -1 || excluded[i] || len(methods[i]) == 0 {
			continue
		}
		for _, issue := range f.Issues {
			if issue.Relation == "extends" && issue.Start >= d.Start && issue.End <= d.End {
				excluded[i] = true
				break
			}
		}
		if !excluded[i] {
			out = append(out, interfaceContract{semantic.DeclarationRef(f.Path, i), methods[i]})
		}
	}
	return out
}

func resolveImplementations(ctx context.Context, index *semantic.Index, names []string, limit int) ([]Edge, error) {
	contracts := map[Ref][]interfaceContract{}
	for _, p := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		root := index.Roots[p]
		contracts[root] = append(contracts[root], directContracts(index.Files[p])...)
	}
	var edges []Edge
	for _, p := range names {
		root := index.Roots[p]
		for i, d := range index.Files[p].Declarations {
			if d.Parent != -1 || d.Kind != "struct" && d.Kind != "type" {
				continue
			}
			owner := semantic.DeclarationRef(p, i)
			for _, contract := range contracts[root] {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if !strings.HasSuffix(p, "_test.go") && strings.HasSuffix(contract.owner.Path, "_test.go") {
					continue
				}
				var err error
				edges, err = contract.match(ctx, index, owner, edges, limit)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return edges, nil
}

// +why=`Buffer the method links until every requirement matches. A conflict invalidates the entire implementation.`
func (c interfaceContract) match(ctx context.Context, index *semantic.Index, owner Ref, edges []Edge, limit int) ([]Edge, error) {
	members := index.Namespace(owner)
	scope := index.Namespace(index.Roots[owner.Path])
	includeTests := strings.HasSuffix(owner.Path, "_test.go")
	confidence, basis := semantic.Constrained, "value_method_set"
	var matches []Ref
	for _, required := range c.methods {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		want := index.Files[required.Path].Declarations[required.Declaration]
		var found Ref
		for _, ref := range members.Members(want.Name) {
			if !ref.IsDeclaration() || !includeTests && strings.HasSuffix(ref.Path, "_test.go") {
				continue
			}
			m := index.Files[ref.Path].Declarations[ref.Declaration]
			if m.Kind != "method" || m.Receiver == "" {
				continue
			}
			if found.IsDeclaration() {
				return edges, nil
			}
			found = ref
		}
		if !found.IsDeclaration() {
			return edges, nil
		}
		got := index.Files[found.Path].Declarations[found.Declaration].Method
		quality := compareSignature(index, scope, got, want.Method)
		if quality == "" {
			return edges, nil
		}
		confidence = confidence.Weaker(quality)
		if got != nil && len(got.Receiver) == 1 && got.Receiver[0].Pointer {
			basis = "pointer_method_set"
		}
		matches = append(matches, found)
	}
	if confidence == semantic.Speculative {
		basis = "method_name_set"
		matches = nil
	}
	if len(edges)+1+len(matches) > limit {
		return nil, ErrEdgeLimit
	}
	edges = append(edges, index.ContractEdge(owner, c.owner, "implements", basis, confidence))
	for i, found := range matches {
		edges = append(edges, index.ContractEdge(found, c.methods[i], "implements", "method_signature", confidence))
	}
	return edges, nil
}

// A missing type binding leaves a candidate. Only a proved conflict rules it out.
func compareSignature(index *semantic.Index, scope semantic.Namespace, got, want *canopy.SignatureFact) semantic.Confidence {
	if got == nil || want == nil || len(got.Receiver) != 1 {
		return semantic.Speculative
	}
	if len(got.Parameters) != len(want.Parameters) || len(got.Results) != len(want.Results) {
		return ""
	}
	result := semantic.Constrained
	for _, pair := range [][2][]canopy.ParameterFact{{got.Parameters, want.Parameters}, {got.Results, want.Results}} {
		for i, a := range pair[0] {
			b := pair[1][i]
			if a.Variadic != b.Variadic {
				return ""
			}
			left, builtinA := signatureType(index, scope, a.Type)
			right, builtinB := signatureType(index, scope, b.Type)
			switch {
			case !left.IsDeclaration() && builtinA == nil, !right.IsDeclaration() && builtinB == nil:
				result = semantic.Speculative
			case left != right, builtinA != nil && !types.Identical(builtinA, builtinB):
				return ""
			}
		}
	}
	return result
}

// Compare declared types by identity and predeclared types with types.Identical
// (byte and uint8, for example, have different spellings). A package declaration
// shadows a builtin. Unresolved aliases and composite types stay unknown.
func signatureType(index *semantic.Index, scope semantic.Namespace, name string) (Ref, types.Type) {
	members := scope.Members(name)
	if len(members) == 1 {
		switch index.Entities[members[0]].Kind {
		case pkg.Type, pkg.Struct, pkg.Interface:
			return members[0], nil
		}
	}
	if len(members) == 0 {
		if t, ok := types.Universe.Lookup(name).(*types.TypeName); ok {
			return Ref{}, t.Type()
		}
	}
	return Ref{}, nil
}

func contracts(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	edges, err := resolveImplementations(ctx, g.Index, paths, limit)
	return g.RecordRelations(edges, nil, err)
}
