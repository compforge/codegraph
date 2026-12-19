package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Register signatures in the declaration's scope before any call can
// request one. The full plan materializes the same queries during this pass.
// +link=component://docs/analysis.md#按需读取签名
func (r Rules) Signatures(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	v := r.values(ctx, g, limit)
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for i, d := range f.Declarations {
			if err := ctx.Err(); err != nil {
				return err
			}
			ref := ir.DeclarationRef(path, i)
			name := d.NameSpan
			if !g.Plan.DemandDriven && f.Lexical.Generic(name) && f.Values.Objects[name] != nil {
				if _, err := v.propertyConstraints(g.Index.SymbolOf(ref).ID, nil); err != nil {
					return err
				}
			}
			_, result := f.Values.Results[name]
			_, rest := f.Values.RestParameters[name]
			if len(f.Values.Parameters[name]) == 0 && !result && !rest {
				continue
			}
			g.Signatures[ref] = ir.Signature{}
			if !g.Plan.DemandDriven {
				if _, _, err := v.signature(ref, inputConstraints|outputConstraints, nil); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

type signatureDemand uint8

const (
	parameterTypes signatureDemand = 1 << iota
	resultType
	inputConstraints
	outputConstraints
)

// Declaration operands (including missing or cyclic aliases) can be settled
// independently. A typeof query on a value can instead depend on active flow.
// Never cache the latter as a finished declaration while its inputs can change.
type signatureInputs struct {
	v       *valueResolver
	read    inference.ReadType
	written annotationCache
	active  bool
	pending bool
}

func (s *signatureInputs) operand(key ir.ExpressionKey) (ir.Type, error) {
	v := s.v
	if s.read == nil {
		return v.readType(key, nil)
	}
	if _, ok := v.graph.Values.Lookup(key); ok {
		return v.readType(key, s.read)
	}
	f := v.files[key.Path]
	expr := writtenOperand(f, key)
	switch expr.Op {
	case ir.NamedType, ir.IntrinsicValue, ir.ComputedType, ir.ObjectType, ir.FunctionType, ir.TypeQuery, ir.CompoundType:
		return s.written.resolve(v, key, expr, s.operand)
	default:
		s.active = true
		t, err := v.readType(key, s.read)
		if !t.Known() {
			s.pending = true
		}
		return t, err
	}
}

// A nil slice or map has not been requested. A non-nil empty answer is
// final, including when no generic parameter occurs in this direction.
// +link=component://docs/analysis.md#按需读取签名
func (v *valueResolver) signature(ref ir.Ref, need signatureDemand, read inference.ReadType) (ir.Signature, bool, error) {
	sig, ok := v.graph.Signatures[ref]
	if !ok {
		return sig, true, nil
	}
	parameters := need&(parameterTypes|inputConstraints) != 0 && sig.Parameters == nil
	result := need&(resultType|outputConstraints) != 0 && sig.Results == nil
	inputs := need&inputConstraints != 0 && sig.InferenceConstraints == nil
	outputs := need&outputConstraints != 0 && sig.ResultConstraints == nil
	if !parameters && !result && !inputs && !outputs {
		return sig, true, nil
	}
	f := v.files[ref.Path]
	d := f.Declarations[ref.Declaration]
	name := d.NameSpan
	q := signatureInputs{v: v, read: read}
	if parameters {
		params := f.Values.Parameters[name]
		sig.Parameters = make([]ir.Type, len(params))
		for i, p := range params {
			t, err := v.annotation(f, p, q.operand)
			if err != nil {
				return ir.Signature{}, false, err
			}
			sig.Parameters[i] = t
		}
		if rest, ok := f.Values.RestParameters[name]; ok {
			t, err := v.annotation(f, rest, q.operand)
			if err != nil {
				return ir.Signature{}, false, err
			}
			sig.Rest = &t
		}
	}
	if result {
		sig.Results = []ir.Type{}
		if expr, ok := f.Values.Results[name]; ok {
			t, err := v.annotation(f, expr, q.operand)
			if err != nil {
				return ir.Signature{}, false, err
			}
			sig.Results = []ir.Type{t}
		}
	}
	if inputs || outputs {
		owner := signatureOwner(f, ref.Declaration)
		if f.Lexical.Generic(owner.Span) {
			var err error
			if inputs {
				sig.InferenceConstraints, err = v.collectInferenceConstraints(owner, sig.Parameters, false, q.operand)
				if err != nil {
					return ir.Signature{}, false, err
				}
			}
			if outputs {
				sig.ResultConstraints, err = v.collectInferenceConstraints(owner, sig.Results, true, q.operand)
				if err != nil {
					return ir.Signature{}, false, err
				}
			}
		}
	}
	if !q.active {
		v.graph.Signatures[ref] = sig
	}
	// Individual slots can be read independently, but the absence of a
	// constraint can only authorize fallback after the whole pattern is known.
	return sig, !q.pending, nil
}

// A constructor binds the class's type parameters.
func signatureOwner(f ir.Facts, index int) ir.SourceLocation {
	d := f.Declarations[index]
	name := d.NameSpan
	if d.Parent >= 0 {
		class := f.Declarations[d.Parent].NameSpan
		if ctor, ok := f.Values.Constructors[class]; ok && ctor == index {
			name = class
		}
	}
	return ir.SourceLocation{Path: f.Path, Span: name}
}

func (v *valueResolver) propertyConstraints(symbol ir.SymbolID, read inference.ReadType) (ir.SlotConstraints, error) {
	if fields, ok := v.graph.PropertyConstraints[symbol]; ok {
		return fields, nil
	}
	if !symbol.Anchor.IsDeclaration() {
		return nil, nil
	}
	inputs := signatureInputs{v: v, read: read}
	var fields ir.SlotConstraints
	for _, ref := range v.graph.Index.SymbolOf(symbol.Anchor).Declarations {
		f := v.files[ref.Path]
		name := f.Declarations[ref.Declaration].NameSpan
		if f.Values == nil || !f.Lexical.Generic(name) || f.Values.Objects[name] == nil {
			continue
		}
		owner := ir.SourceLocation{Path: ref.Path, Span: name}
		shape := ir.Type{Structural: ir.ExpressionKey{Path: owner.Path, Span: name}}
		paths, err := v.collectInferenceConstraints(owner, []ir.Type{shape}, false, inputs.operand)
		if err != nil {
			return nil, err
		}
		if len(paths) != 0 {
			fields = paths
		}
	}
	if !inputs.active {
		v.graph.PropertyConstraints[symbol] = fields
	}
	if inputs.pending {
		return nil, nil
	}
	return fields, nil
}
