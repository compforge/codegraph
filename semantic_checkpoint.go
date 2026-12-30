package codegraph

import (
	"context"
	"fmt"
	"io"

	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/analysis"
)

const checkpointMagic = "CodeGraph Before Call Resolution\x00\x04"

type checkpointHeader struct {
	Metadata artifactHeader
	Level    analysis.Level // Empty batches have no level in the public report.
	Limits   AnalysisLimits
}

// WriteSemanticCheckpoint prepares O1 or O2 inputs for call resolution and writes
// a trusted, source-bearing checkpoint. Discard partial output on error.
// +spec=Call resolution, discovery and all later passes run only on resume.
// +link=component://docs/ir/README.md#恢复依赖分析
func WriteSemanticCheckpoint(ctx context.Context, w io.Writer, snapshot string, documents []Document, opts Options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, err := newDocumentBatch(snapshot, documents, opts)
	if err != nil {
		return err
	}
	if b.opts.Level == analysis.O0 {
		return fmt.Errorf("semantic checkpoint requires O1 or O2")
	}
	h := checkpointHeader{Level: b.opts.Level, Limits: b.opts.Resources.Analysis}
	pending, err := b.beginDocuments(ctx, documents)
	if err != nil {
		return err
	}
	h.Metadata = pending.input.header()
	return writeArtifact(ctx, w, checkpointMagic, h, pending.graph.EncodeCheckpoint)
}

// ResumeSemanticIR finishes one trusted checkpoint without reading workspace
// files or invoking language adapters. Encode the result for later publication.
// +spec=Resuming uses the original plan, evidence and remaining analysis budgets.
// +link=component://docs/ir/README.md#恢复依赖分析
func ResumeSemanticIR(ctx context.Context, r io.Reader) (*SemanticIR, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var h checkpointHeader
	reader, dec, err := readHeader(ctx, r, checkpointMagic, &h)
	if err != nil {
		return nil, err
	}
	if err := h.check(); err != nil {
		return nil, err
	}
	limits := h.Limits.irLimits()
	g, err := ir.DecodeCheckpoint(ctx, dec, pipeline.Plan(h.Level), limits)
	if err != nil {
		return nil, fmt.Errorf("decode semantic checkpoint: %w", err)
	}
	if err := h.Metadata.checkInput(ctx, reader, g.Index); err != nil {
		return nil, err
	}
	a := h.Metadata.Input.Report.Analysis
	if a.TypeSteps != g.Values.Steps || a.FlowSteps != g.FlowSteps {
		return nil, fmt.Errorf("inconsistent semantic checkpoint work counts")
	}
	g.Scope.DocumentTags = h.Metadata.Input.DocumentTags
	pending := pendingAnalysis{graph: g, limits: limits, input: h.Metadata.Input}
	return pending.snapshot(ctx)
}

func (h checkpointHeader) check() error {
	p := h.Metadata.Input
	r, l := p.Report, h.Limits
	a := r.Analysis
	if (h.Level != analysis.O1 && h.Level != analysis.O2) || (a.Level != "" && a.Level != h.Level) ||
		r.Materials.Submitted != r.Materials.Accepted+r.Materials.Excluded+r.Materials.Failed ||
		r.Materials.Excluded < 0 || r.Materials.Failed < 0 ||
		a.Entities != 0 || a.Relations != 0 || a.Evidence != 0 || len(a.Resolutions) != 0 {
		return fmt.Errorf("invalid semantic checkpoint stage or report")
	}
	if l.Entities <= 0 || l.Relations <= 0 || l.Evidence <= 0 || l.RawUses <= 0 || l.Uses <= 0 ||
		l.TypeSteps <= 0 || l.FlowSteps <= 0 || l.SelectionSteps != p.SelectionSteps ||
		a.Duration < 0 || a.RawUses < 0 || a.RawUses > l.RawUses || a.Uses < 0 || a.Uses > l.Uses ||
		a.TypeSteps < 0 || a.TypeSteps > l.TypeSteps || a.FlowSteps < 0 || a.FlowSteps > l.FlowSteps ||
		a.OmittedMemberReads < 0 {
		return fmt.Errorf("invalid semantic checkpoint budgets or counts")
	}
	return nil
}
