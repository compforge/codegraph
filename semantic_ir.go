package codegraph

import (
	"bufio"
	"context"
	"encoding/gob"
	"fmt"
	"io"
	"path"
	"slices"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/selection"
	"github.com/compforge/codegraph/internal/ir"
)

// SemanticIR is the immutable result of analyzing one snapshot, before node
// selection. It can be encoded or published repeatedly, including concurrently.
// +link=component://docs/ir.md#跨进程复用
type SemanticIR struct {
	view  ir.View
	input publicationInput
}

// Store the results of classification, never the callbacks or the whole Options.
type publicationInput struct {
	Report                              BuildReport
	Failures                            map[string]Diagnostic
	DocumentTags, DirectoryTags         map[string][]Tag
	Languages                           map[string]string
	Policy                              selection.Policy
	SelectionSteps                      int
	MaxNodes, MaxRelations, MaxEvidence int
	QueryTimeout                        time.Duration
	MaxQueryHops, MaxResultRows         int
	MaxResultBytes                      int64
}

// Compile analyzes the same explicit batch as Build and stops before selection.
// +spec=Material admission, analysis and diagnostics are fixed at compile time.
// +link=component://docs/ir.md#跨进程复用
func Compile(ctx context.Context, snapshot string, documents []Document, opts Options) (*SemanticIR, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := documentBuilder(snapshot, documents, opts)
	if err != nil {
		return nil, err
	}
	// An empty admission returns the initial Builder result without running
	// any stages. Its report has no analysis level, even with an explicit Level.
	if len(documents) == 0 {
		view := ir.NewGraph(ir.BuildScope{}, ir.Limits{}).View()
		return &SemanticIR{view: view, input: b.opts.publicationInput(b.Report())}, nil
	}
	session, err := b.documentSession()
	if err != nil {
		return nil, err
	}
	if err := session.stageBatch(ctx, documents); err != nil {
		return nil, err
	}
	s, err := b.compilation(b.documents, b.failures).analyze(ctx)
	if err != nil {
		return nil, err
	}

	// Parse failures can still produce Document nodes. An override may select
	// directories that were absent from the original publication policy.
	p := &s.input
	for name, d := range p.Failures {
		if d.Code == "parse_error" {
			p.DocumentTags[name] = b.tagMatcher.DocumentTags(Document{Path: name})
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
			p.DirectoryTags[parent] = b.tagMatcher.DirectoryTags(parent)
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
func (s *SemanticIR) Publish(ctx context.Context, override *AdmissionPolicy) (*Graph, error) {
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
	return s.publish(ctx, policy, emission.Options{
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
	if _, err := io.WriteString(w, semanticIRHeader); err != nil {
		return err
	}
	enc := gob.NewEncoder(w)
	if err := enc.Encode(artifactHeader{Input: s.input, HasKindFilter: s.input.Policy.NodeKinds != nil}); err != nil {
		return fmt.Errorf("encode semantic IR metadata: %w", err)
	}
	return s.view.Encode(ctx, enc)
}

// DecodeSemanticIR reads one complete, trusted artifact from the same format
// version. It does not access the workspace or invoke language adapters.
func DecodeSemanticIR(ctx context.Context, r io.Reader) (*SemanticIR, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(r)
	var magic [len(semanticIRHeader)]byte
	if _, err := io.ReadFull(reader, magic[:]); err != nil {
		return nil, fmt.Errorf("read semantic IR header: %w", err)
	}
	if string(magic[:]) != semanticIRHeader {
		return nil, fmt.Errorf("unsupported semantic IR format or version")
	}
	dec := gob.NewDecoder(reader)
	var h artifactHeader
	if err := dec.Decode(&h); err != nil {
		return nil, fmt.Errorf("decode semantic IR metadata: %w", err)
	}
	if !h.HasKindFilter && h.Input.Policy.NodeKinds != nil {
		return nil, fmt.Errorf("inconsistent semantic IR kind filter")
	}
	if h.HasKindFilter && h.Input.Policy.NodeKinds == nil {
		h.Input.Policy.NodeKinds = []NodeKind{}
	}
	view, err := ir.DecodeView(ctx, dec)
	if err != nil {
		return nil, fmt.Errorf("decode semantic IR: %w", err)
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("trailing semantic IR data")
	}
	s := &SemanticIR{view: view, input: h.Input}
	if err := s.checkInput(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *SemanticIR) checkInput(ctx context.Context) error {
	p := &s.input
	r := p.Report
	empty := r.Materials == (MaterialReport{}) && len(p.Failures) == 0 && r.Analysis.Level == ""
	if r.Snapshot == "" || (!empty && r.Analysis.Level != O0 && r.Analysis.Level != O1 && r.Analysis.Level != O2) ||
		p.SelectionSteps <= 0 || p.MaxNodes <= 0 || p.MaxRelations <= 0 || p.MaxEvidence <= 0 ||
		p.MaxQueryHops <= 0 || p.MaxResultRows <= 0 || p.MaxResultBytes <= 0 || p.QueryTimeout <= 0 {
		return fmt.Errorf("invalid semantic IR metadata or budgets")
	}
	if r.Materials.Accepted != len(r.Documents) || !slices.Equal(r.Documents, slices.Sorted(s.view.Paths())) {
		return fmt.Errorf("inconsistent semantic IR document list")
	}
	documents := make(map[string]Document, len(r.Documents)+len(p.Failures))
	for _, name := range r.Documents {
		f := s.view.File(name)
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
