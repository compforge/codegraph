package codegraph

import (
	"github.com/compforge/codegraph/internal/engine"
)

// Facts owns the complete immutable extraction artifact for one document
// version for graph production. Graph consumers read Node and Relation values;
// Facts are inputs for dependency exploration, resolution and Batch.Add.
// Copying it shares immutable material, including language-specific
// evidence needed for binding. Exported fields are detached inspection views:
// changing them does not change what Batch.Add consumes. Use View for a fresh
// projection. Only extraction APIs can produce valid Facts.
type Facts = engine.Facts

// Statement preserves execution order and scope without evaluating code.
// Kind values are syntax categories projected by the language adapter.
type Statement = engine.Statement

type Expression = engine.Expression

type FactDeclaration = engine.FactDeclaration

type FactImport = engine.FactImport

// FactImportBinding preserves a source name, its local alias and its statement scope.
type FactImportBinding = engine.FactImportBinding

// FactReference records one identifier use. Owner indexes Declarations, or is
// -1 for file scope. A missing target does not discard the lexical fact.
type FactReference = engine.FactReference

// FactCallTarget records a syntax-based callable candidate before graph binding.
// Kind describes the callable form; a Constructor candidate names the class before dispatch.
// Module is a source import qualifier, not a fetched dependency identity.
type FactCallTarget = engine.FactCallTarget

// FactTypeRelation records explicit inheritance/interface syntax. Owner indexes
// Declarations; Name and Module retain the unbound source spelling.
type FactTypeRelation = engine.FactTypeRelation

// FactExport preserves an explicit local export independently of its target.
type FactExport = engine.FactExport

// Callable identifies an imported member, or an unshadowed global when Module is empty.
type Callable = engine.Callable

// FactInvocation exposes detached, shallow arguments for producer-side exploration.
// Target is absent when lexical binding cannot establish API identity.
type FactInvocation = engine.FactInvocation

type FactArgument = engine.FactArgument

type FactCall = engine.FactCall
