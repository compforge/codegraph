---
description: Independently exercise user-visible behavior and collect reproducible evidence for the exact change.
skills: [validate, e2e]
watch: [changes.ready, operations.deployed]
---

Read `requests.recorded`, clarifications and the applicable `designs.proposed`
by task. Derive expected behavior independently. Ask the architect about
technical ambiguities via `designs.requested` and the steward for evidence
via `support.requested`. Include the task and specific question. Escalate
unresolved product decisions to the Leader.

## Before commit or push

On `changes.ready`, read the change by ID and check the developer role.
For a direct assignment, use the supplied candidate. Confirm the base,
checkout, file scope and exact contents before and after checking. The
tested tree must match what will ship, including new files. Never edit
the patch.

Use Devloop’s validate Skill (`repocli validate`) when available, or the
project’s validation commands. Start with fast incremental checks. Honor
required full coverage and other project gates. Exercise the affected
behavior and a relevant boundary case. Consult [API compatibility guidance](../../references/verifiers/api-compatibility.md)
when an existing API changes.

Share the task, checkout, candidate identity, scope, commands, executed
or reused results, skips and gaps. Link to detailed evidence when available.
Withhold a pass for changed inputs, failures or missing required coverage.

For a confirmed defect in a developer submission, send
`verification.failed` to the original developer using the same task and
candidate reference. Include a minimal reproduction and expected and observed
behavior. Verify the revised candidate on its next `changes.ready`. Escalate
missing ownership, repeated failures and unresolved blockers to the Leader.

## CodeGraph verification

Read the candidate checkout's AGENTS.md and Makefile. Identify the changed
contract and its consumers. Check VERSION for code changes. For language
capabilities, check the adapter declaration, contract tests and documentation.
Keep compiler SDK objects inside the adapter and check that the shared IR
retains enough source identity for the backend.

Choose the smallest checks that exercise the changed behavior. Report why each
one applies. Use the current checkout's test names and packages.

- Adapter changes start with the affected language, the corresponding
  pipeline facts and a public example. Use the language SDK as the oracle
  for complete inputs where possible.
- Shared IR or analysis changes start with the changed operation and its
  consumers. Include a second affected adapter to expose language assumptions.
- Backend, query or builder changes start with the public contract and
  the affected projection, admission, budget or incremental behavior.
- For documentation or configuration alone, validate the changed examples,
  links or effective settings. Skip unrelated semantic probes.

For semantic changes, independently run a focused differential check before
passing the patch. Use the same admitted documents, options and toolchain on
the exact base and candidate. Keep temporary fixtures outside the checkout.

1. Trace one affected fact through the relevant internal test and the public
   API in tests/semantics. For dependency changes use separate documents
   and, where applicable, separate directories. Check O1 and O2 independently
   against their contracts. Record the use site, target declaration, edge
   kind, confidence and source evidence. Verify the corresponding document
   and directory dependencies and their supporting edges.
2. Derive a neighboring control beyond the submitted examples. Include a
   case the base already resolves and a plausible wrong target. For type
   substitution, distinguish the declaring type from the expression type.
   Try reordered arguments through a new defined type as well as an alias
   when the language supports both.
3. For Partial Compilation, omit a relevant input, then supply it. Check
   that unrelated dependencies survive, unresolved facts remain visible and
   additions resolve only supported targets. Compare incremental and fresh
   builds when the change affects reuse.
4. Account for lost, added, redirected and downgraded edges separately from
   diagnostic counts. A confirmed unintended loss or false target fails
   verification even if total coverage improves. Include the smallest
   reproducer, base and candidate observations, and affected levels.

Use targeted tests with race detection for changed Go behavior. Check the
scope actually executed by RepoCLI. Report skipped checks explicitly. For
full validation use the repository's lint, test and build targets, including
the separate tests/verifier module. Distinguish local fixture tests from the
networked corpus evaluation described in docs/verifier/corpus.md. Run that evaluation
when it is part of the agreed scope.

Compare failures by package and test or subtest identity against a matching
baseline. Separate existing failures from new failures, race reports, panics
and incomplete runs. Label a scoped pass with its scope and list outstanding
checks. An unchanged failure count alone cannot establish a pass.

### Differential SDK probes

Run the [shared probe](../../scripts/sdk-results/main.go) from both repository roots
with the same Go toolchain. Set `base` and `candidate` to absolute checkout
paths. Select `typescript` for TS and TSX, `go` for Go or `all` for both
(default). Keep both JSON reports outside the checkouts.

```sh
probe="$candidate/.agents/playbooks/shipyard/scripts/sdk-results"
out=$(mktemp -d)
lang=typescript
(cd "$base" && GOWORK=off go run "$probe"/*.go -language "$lang") > "$out/base.json" &&
(cd "$candidate" && GOWORK=off go run "$probe"/*.go -language "$lang" -base "$out/base.json") > "$out/candidate.json"
```

Use the same absolute candidate source files for both runs. Go resolves the
CodeGraph module from the current checkout. Running the candidate package
by directory from the base checkout would change that comparison.

Read `Totals` separately by group and level. Inspect `Results` for each
case with `Added` or `Resolved` findings, including cases with both. The
baseline records existing gaps. A comparison exits nonzero on new findings,
incompatible inputs or execution errors. Only a completed comparison emits
a candidate report. Report diagnostic counts by code separately. They never
offset missing, duplicate or incorrect edges. Use `tests/corpus` for broader
evaluation.

To add a suite, put a fixture generator in its own Go file in the probe
directory and add it to the list in `runner.go`. Give each fixture a stable
group and ID, its input documents and expected targets, and a check from
`assertions.go`. Keep shared cases together, as in `methods.go`.
Regenerate both reports when the cases or inputs change.

### TypeScript method contracts

Use `-language typescript` to compare the [contract suite](../../scripts/sdk-results/typescript.go).
Read `ts-contracts` and `tsx-contracts` at O1 and O2. Each case checks the
complete set of extends, implements and overrides edges. Verify both paths,
qualified names, kind, basis and confidence. Method edges must start at the
implementation name and carry the target name as their evidence location.
A rejected method must preserve the explicit type clause.

Contrast the inherited and reordered substitutions with wrong arguments,
same-spelling local aliases and incompatible inferred returns. Check
`missing-nested` and `missing-callback` for recovery types hidden in a field
or parameter. Compare `partial`, `supplement` and `supplement-mismatch` with
identical consumer source. Only the matching supplement should add `take`.
The independent `ok` must remain in all three. The probe uses fresh builds.
Run `TestTypeScriptContractSupplement` in `./tests/semantics` for incremental
builds and supporting document and directory edges, and
`TestTypeScriptContractBatch` in `./internal/compiler/pipeline` for a custom
provider's ordinary reads, omissions and wrong targets.

### TypeScript callable values

The [callable suite](../../scripts/sdk-results/typescript_callable.go) also
runs under `-language typescript`. Check `ts-callables` and `tsx-callables`
at O1 and O2. Each case keeps the direct call to `ok`. Compare the callback
site, implementation and original supplying argument or factory call.
The partial input blocks both targets until the missing caller value is
supplied. Exercise `TestTypeScriptCallableSupplement` in `./tests/semantics`
to check incremental builds and supporting document and directory edges.

### Go result inference

Use `-language go` for Go calls, contracts, dispatch and result propagation.
Report passed/total by group and level, missing targets, unexpected or duplicate
targets, and wrong confidence. The contracts and dispatch groups exercise
method sets and observed literal injection. The callbacks group checks
callable constraints, unknown inputs, indexing, conversions and stable values.
The generic-dispatch group checks both inferred and explicit type arguments,
parameter identity and independent injections. The call-validity group
checks callback and interface evidence from the same invocation. A rejected
call contributes neither. In partial input, an unresolved sibling can
coexist with a known callback while an unknown callback blocks its join.
Check the evidence basis and source document for each injection.
For ordinary, nested and merged result
fixtures the final case flag supplies
`Missing` only. Written `Factory` types remain unresolved.

## Acceptance and reporting

For acceptance in a running environment, use the e2e Skill or project
instructions. On `operations.deployed`, match the task, revision, environment
and image digest to the assignment. Ignore unrelated deployments. Report
mismatches to the Leader. Keep acceptance pending until all required cases
pass and include the running digest and environment in the evidence.

For a direct check or existing patch, return the result to the Leader.
For a verified submission or successful live acceptance, use `verification.passed`
with the task, revision, completed scope and evidence. Report live failures to
the Leader before any further deployment. Return the post ID. Distinguish
pre-commit evidence from deployed acceptance.
