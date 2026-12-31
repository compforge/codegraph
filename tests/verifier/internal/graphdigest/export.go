// Package graphdigest compares published facts independently of execution costs.
package graphdigest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Export keeps the detached projections alive while the resource probe samples them.
type Export struct {
	nodes                  []cg.Node
	relations              []cg.Relation
	symbols                []string
	documents, directories []cg.Relation
}

func Capture(g *cg.Graph) Export {
	return Export{g.Nodes(), g.Relations(), g.SymbolIDs(), g.DocumentDependencies(), g.DirectoryDependencies()}
}

// +spec=Use the same ordered JSON stream for the resource probe and corpus benchmarks.
// +link=component://docs/verifier/resources.md
func (e Export) Digest(r analysis.GraphReport) (string, error) {
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for _, v := range []any{e.nodes, e.relations, e.symbols, e.documents, e.directories, r.Documents, r.Diagnostics, r.Remarks} {
		if err := enc.Encode(v); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}
