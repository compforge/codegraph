.PHONY: fmt fix lint test build eval test-cases test-case-oracles test-corpus test-python-corpus setup-typescript-corpus test-typescript-corpus

PYTHON ?= python3
NODE ?= node

CASE_REPORT_DIR ?= $(CURDIR)/.case-results
CORPUS ?= all
CORPUS_REPORT_DIR ?= $(CURDIR)/.corpus-results
CORPUS_REEVALUATE_DIR ?=
CORPUS_BASELINE_DIR ?=

# Cases may intentionally contain incomplete or malformed source.
GO_FILES = $$(find . -name '*.go' -not -path './.git/*' -not -path './tests/cases/testdata/*')

fmt:
	gofmt -w $(GO_FILES)

fix: fmt
	ruff check --fix tests/verifier/oracle/python
	ruff format tests/verifier/oracle/python

lint:
	$(NODE) --check tests/verifier/oracle/typescript/oracle.mjs
	$(NODE) --check tests/verifier/oracle/typescript/oracle.test.mjs
	ruff check tests/verifier/oracle/python
	ruff format --check tests/verifier/oracle/python
	@test -z "$$(gofmt -l $(GO_FILES))"
	go vet ./...
	cd tests/verifier && go vet ./...

test:
	$(NODE) --test tests/verifier/oracle/typescript/oracle.test.mjs semantics/typescript/declarations.test.mjs
	$(PYTHON) -m unittest discover -s tests/verifier/oracle/python -p 'test_*.py'
	go test -race -count=1 ./...
	cd tests/verifier && go test -race -count=1 ./...

build:
	go build ./...
	cd tests/verifier && go test -run '^$$' ./...

test-cases:
	go test -count=1 -v ./tests/cases -args -language "$(LANGUAGE)" -case "$(CASE)" \
		-trace-passes=$(or $(CASE_TRACE),false) -dump-after "$(DUMP_AFTER)" -dump-path "$(DUMP_PATH)"

test-case-oracles:
	cd tests/verifier/evaluation && go test -v -run '^TestCaseOracles$$' -count=1 -python='$(PYTHON)' -node='$(NODE)' -case-report-dir='$(CASE_REPORT_DIR)' -case="$(CASE)" -language="$(LANGUAGE)"

# Evaluate all selected languages and print their shared scorecard.
eval: test-corpus

# Explicit network corpus; ordinary test runs only the evaluator's local contracts.
test-corpus:
	cd tests/verifier/evaluation && go test -v -run '^TestRepositories$$' -count=1 -timeout=20m -python='$(PYTHON)' -node='$(NODE)' -corpus='$(CORPUS)' -report-dir='$(CORPUS_REPORT_DIR)' -baseline-dir='$(CORPUS_BASELINE_DIR)' -reevaluate-dir='$(CORPUS_REEVALUATE_DIR)'

# Pure source analysis: no package imports, application execution or services.
test-python-corpus:
	$(MAKE) test-corpus CORPUS=python-stdx,agentue,pydump-analyzer

# Install only the pinned compiler oracle; never install target application code.
setup-typescript-corpus:
	cd tests/verifier/oracle/typescript && npm ci --ignore-scripts --no-audit --no-fund

test-typescript-corpus:
	$(MAKE) test-corpus CORPUS=doctor
