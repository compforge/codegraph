package engine

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=An import gains a direct type binding when its source arrives.
// Only the type use contributes a semantic dependency to higher levels.
// +link=component://docs/backend/kinds.md#nodekind-与-relationkind
func TestTypeAliasProjection(t *testing.T) {
	ctx := t.Context()
	batch, err := NewBatch("aliases", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := batch.addDocumentsSync(ctx, Document{Path: "api/index.ts", Content: []byte("import type {Entry} from '../model/entry'; export type Item = Entry")}); err != nil {
		t.Fatal(err)
	}
	first := batch.Result()
	if _, err := batch.addDocumentsSync(ctx, Document{Path: "model/entry.ts", Content: []byte("export interface Entry {id: number}")}); err != nil {
		t.Fatal(err)
	}
	g := batch.Result()
	const q = "MATCH (:TypeAlias {name:'Item'})-[r:aliases {level:'symbol'}]->(:Interface {name:'Entry'}) RETURN r"
	if rows := query(t, first, q, nil); len(rows) != 0 {
		t.Fatal("changed earlier publication", rows)
	}
	rows := query(t, g, q, nil)
	if len(rows) != 1 {
		t.Fatal("expected one type alias", rows)
	}
	alias := rows[0]["r"].(pkg.Relation)
	uses := g.RelationsFrom(alias.Source, pkg.UsesType)
	if len(uses) != 1 || uses[0].Target != alias.Target || uses[0].Location != alias.Location {
		t.Fatalf("alias %v, uses %v", alias, uses)
	}
	for _, deps := range [][]pkg.Relation{g.DocumentDependencies(), g.DirectoryDependencies()} {
		if len(deps) != 1 || !slices.Contains(deps[0].SourceRelationIDs, uses[0].ID) || slices.Contains(deps[0].SourceRelationIDs, alias.ID) {
			t.Fatalf("expected type use alone among the two proofs: %v", deps)
		}
	}
}

// +case=A second star export invalidates the unique type alias but keeps
// both use candidates. The earlier graph keeps the original binding.
// +link=component://docs/engine.md#围绕-semantic-graph-协作
func TestTypeAliasRetraction(t *testing.T) {
	batch, err := NewBatch("aliases", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := batch.addDocumentsSync(t.Context(),
		Document{Path: "app.ts", Content: []byte("import type {Entry} from './api'; export type Item = Entry")},
		Document{Path: "api.ts", Content: []byte("export * from './one'; export * from './two'")},
		Document{Path: "one.ts", Content: []byte("export interface Entry {id: number}")},
	); err != nil {
		t.Fatal(err)
	}
	first := batch.Result()
	if _, err := batch.addDocumentsSync(t.Context(), Document{Path: "two.ts", Content: []byte("export interface Entry {name: string}")}); err != nil {
		t.Fatal(err)
	}
	const aliases = "MATCH (:TypeAlias {name:'Item'})-[r:aliases]->(:Interface) RETURN r"
	const uses = "MATCH (:TypeAlias {name:'Item'})-[r:uses_type]->(:Interface) RETURN r"
	if len(query(t, first, aliases, nil)) != 1 || len(query(t, first, uses, nil)) != 1 {
		t.Fatal("lost the original unique binding")
	}
	current := batch.Result()
	if rows := query(t, current, aliases, nil); len(rows) != 0 {
		t.Fatalf("retained a unique alias: %v", rows)
	}
	rows := query(t, current, uses, nil)
	if len(rows) != 2 {
		t.Fatalf("expected both candidates: %v", rows)
	}
	for _, row := range rows {
		if r := row["r"].(pkg.Relation); r.Confidence != pkg.Constrained {
			t.Fatalf("ambiguous type use: %v", r)
		}
	}
}
