package evaluation_test

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

// A case and a pinned repository use the same reference readers. Their
// configuration and source selection are independent of graph assertions.
type oracleInputs struct {
	Language    string
	ConfigDir   string
	SourceRoot  string
	ModuleRoots []string
}

// Project metadata is independent of the reference compiler's symbol bindings.
type inputMetadata struct {
	Files          []oracle.InputFile `json:"inputs"`
	Toolchain      string             `json:"toolchain"`
	WorkspacePaths map[string]string  `json:"workspacePaths"`
}

func (in oracleInputs) load(ctx context.Context, root string) (*oracle.Snapshot, []cg.Document, inputMetadata, error) {
	switch in.Language {
	case "go":
		o, docs, files, err := oracle.LoadGo(ctx, root, in.ModuleRoots...)
		return o, docs, inputMetadata{Files: files}, err
	case "python":
		o, docs, files, version, err := loadPythonOracle(ctx, root, in.SourceRoot, filepath.Join(in.ConfigDir, "bindings.json"))
		return o, docs, inputMetadata{Files: files, Toolchain: "CPython " + version}, err
	case "javascript", "typescript":
		return loadTypeScriptOracle(ctx, root, filepath.Join(in.ConfigDir, "profile.json"))
	default:
		return nil, nil, inputMetadata{}, fmt.Errorf("unsupported oracle language %q", in.Language)
	}
}

func observeSources(ctx context.Context, builder *cg.Builder, docs []cg.Document) (observed, error) {
	if err := builder.AddDocuments(ctx, docs...); err != nil {
		return observed{}, err
	}
	report, err := builder.Wait(ctx)
	g := builder.Result()
	if err != nil {
		return observed{}, err
	}
	a := observed{Nodes: g.Nodes(), Relations: g.Relations(), Report: report}
	failedDocuments := map[string]bool{}
	for _, d := range report.Diagnostics {
		if d.Code == "parse_error" {
			failedDocuments[d.Location.Path] = true
		}
	}
	for _, doc := range docs {
		// A local parser gap is measurable missing evidence, not an oracle or
		// whole-build failure. Do not retry its extraction and erase that distinction.
		if failedDocuments[doc.Path] {
			continue
		}
		facts, err := builder.Extract(ctx, doc)
		if err != nil {
			return observed{}, err
		}
		a.Facts = append(a.Facts, facts)
	}
	return observeQueries(ctx, g, a)
}

func observeQueries(ctx context.Context, g *cg.Graph, a observed) (observed, error) {
	// Compare every original fact with the direct accessors. Cypher also exposes
	// document and directory dependencies derived from those same facts.
	for _, check := range []struct {
		query, key string
		values     map[string]any
	}{
		{"MATCH (n) RETURN n", "n", nodeValues(a.Nodes)},
		{"MATCH ()-[r]->() WHERE r.kind <> 'depends_on' RETURN r", "r", relationValues(a.Relations)},
	} {
		rows, err := g.Query(ctx, check.query, nil)
		if err != nil {
			return observed{}, err
		}
		if len(rows) != len(check.values) {
			return observed{}, fmt.Errorf("query projection count: %s", check.query)
		}
		seen := map[string]bool{}
		for _, row := range rows {
			value := row[check.key]
			var id string
			switch v := value.(type) {
			case cg.Node:
				id = v.ID
			case cg.Relation:
				id = v.ID
			}
			if seen[id] || !reflect.DeepEqual(check.values[id], value) {
				return observed{}, fmt.Errorf("query projection differs: %s", id)
			}
			seen[id] = true
		}
	}
	edges, err := observeDependencies(ctx, g)
	if err != nil {
		return observed{}, err
	}
	a.Dependencies = edges
	return a, nil
}

// Keep published endpoints so re-evaluation never reconstructs old levels with a new projector.
func observeDependencies(ctx context.Context, g *cg.Graph) ([]dependencyEdge, error) {
	rows, err := g.Query(ctx, "MATCH (s)-[:depends_on]->(t) RETURN s.id AS src, t.id AS dst ORDER BY s.id, t.id", nil)
	if err != nil {
		return nil, fmt.Errorf("observe dependency levels: %w", err)
	}
	edges := make([]dependencyEdge, 0, len(rows))
	for _, row := range rows {
		src, okS := row["src"].(string)
		dst, okT := row["dst"].(string)
		if !okS || !okT || src == "" || dst == "" {
			return nil, fmt.Errorf("missing dependency endpoints: %v", row)
		}
		edges = append(edges, dependencyEdge{src, dst})
	}
	return edges, nil
}

func nodeValues(nodes []cg.Node) map[string]any {
	out := map[string]any{}
	for _, n := range nodes {
		out[n.ID] = n
	}
	return out
}
func relationValues(edges []cg.Relation) map[string]any {
	out := map[string]any{}
	for _, r := range edges {
		out[r.ID] = r
	}
	return out
}
