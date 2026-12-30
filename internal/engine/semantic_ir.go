package engine

import (
	"bufio"
	"context"
	"encoding/gob"
	"fmt"
	"io"
	"iter"
	"path"
	"slices"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/backend/selection"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// SemanticIR is the immutable result of analyzing one snapshot, before node
// selection. It can be encoded or published repeatedly, including concurrently.
// +link=component://docs/ir/README.md#跨进程复用
type SemanticIR struct {
	view  ir.View
	input publicationInput
}

// ResolvedUse is a successful semantic use before publication filtering.
// Origin can identify a builtin or external boundary without a local target.
type ResolvedUse struct {
	pkg.Resolution
	Name     string
	Location pkg.Location
}

// Passed yields resolved uses in one document on demand. Like ResolutionCounts,
// it counts each use once, excluding structural inheritance clauses.
// +link=component://docs/analysis.md#分析备注
func (s *SemanticIR) Passed(path string) iter.Seq[ResolvedUse] {
	return func(yield func(ResolvedUse) bool) {
		for u := range s.view.Uses(path) {
			if u.IsHeritage() || u.Status != pkg.StatusResolved {
				continue
			}
			name, _, span := s.view.Syntax(path, u.UseSite)
			if !yield(ResolvedUse{Resolution: u.Resolution, Name: name, Location: emission.Location(s.view.File(path), span)}) {
				return
			}
		}
	}
}

// Store the results of classification, never the callbacks or the whole Options.
type publicationInput struct {
	Report                              analysis.GraphReport
	Failures                            map[string]pkg.Diagnostic
	DocumentTags, DirectoryTags         map[string][]Tag
	Languages                           map[string]string
	Policy                              selection.Policy
	SelectionSteps                      int
	MaxNodes, MaxRelations, MaxEvidence int
	QueryTimeout                        time.Duration
	MaxQueryHops, MaxResultRows         int
	MaxResultBytes                      int64
}

// Compile analyzes the same explicit batch as Analyze and stops before selection.
// +spec=Material admission, analysis and diagnostics are fixed at compile time.
// +link=component://docs/ir/README.md#跨进程复用
func Compile(ctx context.Context, snapshot string, documents []Document, opts Options) (*SemanticIR, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := newDocumentBatch(snapshot, documents, opts)
	if err != nil {
		return nil, err
	}
	pending, err := b.beginDocuments(ctx, documents)
	if err != nil {
		return nil, err
	}
	return pending.snapshot(ctx)
}

func (b *Batch) beginDocuments(ctx context.Context, documents []Document) (*pendingAnalysis, error) {
	// An empty admission returns the initial Batch result without running
	// any stages. Its report has no analysis level, even with an explicit Level.
	if len(documents) == 0 {
		return &pendingAnalysis{graph: ir.NewGraph(ir.AnalysisScope{}, ir.Limits{}), input: b.opts.publicationInput(b.Report())}, nil
	}
	if err := b.stageBatch(ctx, documents); err != nil {
		return nil, err
	}
	e := b.newCompilation(b.documents, b.failures)
	s, err := e.begin(ctx)
	if err != nil {
		return nil, err
	}

	// Parse failures can still produce Document nodes. An override may select
	// directories that were absent from the original publication policy.
	p := &s.input
	for name, d := range p.Failures {
		if d.Code == "parse_error" {
			p.DocumentTags[name] = e.tags.DocumentTags(Document{Path: name})
		}
	}
	p.DirectoryTags = map[string][]Tag{}
	p.Languages = map[string]string{}
	for name := range p.DocumentTags {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p.Languages[name] = Language(name)
		for parent := path.Dir(name); ; parent = path.Dir(parent) {
			if _, ok := p.DirectoryTags[parent]; ok {
				break
			}
			p.DirectoryTags[parent] = e.tags.DirectoryTags(parent)
			if parent == "." {
				break
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

// Publish builds a fresh graph using the saved publication and query budgets.
// A nil override keeps the original policy. Only NodeKinds, GlobalVariablesOnly
// and IncludeDependencyBridges apply here. ParseTags and ExcludedTags cannot
// change the materials that Compile admitted.
func (s *SemanticIR) Publish(ctx context.Context, override *AdmissionPolicy) (*graph.Graph, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.input.Report.Snapshot == "" {
		return nil, fmt.Errorf("missing semantic IR")
	}
	p := &s.input
	policy := p.Policy
	if override != nil {
		policy = override.selectionPolicy()
	}
	return p.publish(ctx, s.view.EmitIndex, policy, emission.Options{
		MaxNodes: p.MaxNodes, MaxRelations: p.MaxRelations, MaxEvidence: p.MaxEvidence,
		Language:      func(name string) string { return p.Languages[name] },
		DocumentTags:  func(name string) []Tag { return slices.Clone(p.DocumentTags[name]) },
		DirectoryTags: func(name string) []Tag { return slices.Clone(p.DirectoryTags[name]) },
	})
}

const semanticIRHeader = "CodeGraph Semantic IR\x00\x01"

type artifactHeader struct {
	Input publicationInput
	// Gob elides empty slices. A nil kind filter admits all, an empty one none.
	HasKindFilter bool
}

// Encode writes a versioned artifact containing source bytes and analysis
// results. Protect it like source code. Discard partial output on error.
func (s *SemanticIR) Encode(ctx context.Context, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.input.Report.Snapshot == "" {
		return fmt.Errorf("missing semantic IR")
	}
	return writeArtifact(ctx, w, semanticIRHeader, s.input.header(), s.view.Encode)
}

func (p publicationInput) header() artifactHeader {
	return artifactHeader{Input: p, HasKindFilter: p.Policy.NodeKinds != nil}
}

func writeArtifact(ctx context.Context, w io.Writer, magic string, header any, encode func(context.Context, *gob.Encoder) error) error {
	if _, err := io.WriteString(w, magic); err != nil {
		return err
	}
	enc := gob.NewEncoder(w)
	if err := enc.Encode(header); err != nil {
		return fmt.Errorf("encode semantic IR metadata: %w", err)
	}
	return encode(ctx, enc)
}

// DecodeSemanticIR reads one complete, trusted artifact from the same format
// version. It does not access the workspace or invoke language adapters.
func DecodeSemanticIR(ctx context.Context, r io.Reader) (*SemanticIR, error) {
	var h artifactHeader
	reader, dec, err := readHeader(ctx, r, semanticIRHeader, &h)
	if err != nil {
		return nil, err
	}
	view, err := ir.DecodeView(ctx, dec)
	if err != nil {
		return nil, fmt.Errorf("decode semantic IR: %w", err)
	}
	if err := h.checkInput(ctx, reader, view); err != nil {
		return nil, err
	}
	return &SemanticIR{view: view, input: h.Input}, nil
}

func readHeader(ctx context.Context, r io.Reader, magic string, header any) (*bufio.Reader, *gob.Decoder, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	reader := bufio.NewReader(r)
	data := make([]byte, len(magic))
	if _, err := io.ReadFull(reader, data); err != nil {
		return nil, nil, fmt.Errorf("read semantic IR header: %w", err)
	}
	if string(data) != magic {
		return nil, nil, fmt.Errorf("unsupported semantic IR stage, format or version")
	}
	dec := gob.NewDecoder(reader)
	if err := dec.Decode(header); err != nil {
		return nil, nil, fmt.Errorf("decode semantic IR metadata: %w", err)
	}
	return reader, dec, nil
}

func (h *artifactHeader) checkInput(ctx context.Context, reader *bufio.Reader, view interface {
	Paths() iter.Seq[string]
	File(string) ir.SourceFile
}) error {
	if _, err := reader.ReadByte(); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("trailing semantic IR data")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p := &h.Input
	if !h.HasKindFilter && p.Policy.NodeKinds != nil {
		return fmt.Errorf("inconsistent semantic IR kind filter")
	}
	if h.HasKindFilter && p.Policy.NodeKinds == nil {
		p.Policy.NodeKinds = []pkg.NodeKind{}
	}
	r := p.Report
	empty := r.Materials == (analysis.MaterialReport{}) && len(p.Failures) == 0 && r.Analysis.Level == ""
	if r.Snapshot == "" || (!empty && r.Analysis.Level.Validate() != nil) ||
		p.SelectionSteps <= 0 || p.MaxNodes <= 0 || p.MaxRelations <= 0 || p.MaxEvidence <= 0 ||
		p.MaxQueryHops <= 0 || p.MaxResultRows <= 0 || p.MaxResultBytes <= 0 || p.QueryTimeout <= 0 {
		return fmt.Errorf("invalid semantic IR metadata or budgets")
	}
	if r.Materials.Accepted != len(r.Documents) || !slices.Equal(r.Documents, slices.Sorted(view.Paths())) {
		return fmt.Errorf("inconsistent semantic IR document list")
	}
	documents := make(map[string]Document, len(r.Documents)+len(p.Failures))
	for _, name := range r.Documents {
		f := view.File(name)
		documents[name] = Document{Path: name, Gitlink: f.Gitlink, Symlink: f.Symlink}
	}
	for name, d := range p.Failures {
		if _, ok := documents[name]; ok || d.Location.Path != name {
			return fmt.Errorf("invalid failed document %q", name)
		}
		documents[name] = Document{Path: name}
	}
	for name, doc := range documents {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := doc.validate(); err != nil {
			return err
		}
		if d, failed := p.Failures[name]; failed && d.Code != "parse_error" {
			continue
		}
		_, hasLanguage := p.Languages[name]
		if _, ok := p.DocumentTags[name]; !ok || !hasLanguage {
			return fmt.Errorf("incomplete semantic IR metadata for %q", name)
		}
		for parent := path.Dir(name); ; parent = path.Dir(parent) {
			if _, ok := p.DirectoryTags[parent]; !ok {
				return fmt.Errorf("missing directory tags for %q", parent)
			}
			if parent == "." {
				break
			}
		}
	}
	return validateDocumentBoundaries(documents)
}
