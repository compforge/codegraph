.PHONY: measure-resources fmt fix lint test build eval test-cases test-case-oracles test-corpus test-python-corpus setup-typescript-corpus test-typescript-corpus test-scheduler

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

NODE_TESTS := tests/verifier/oracle/typescript/oracle.test.mjs semantics/typescript/declarations.test.mjs
PYTHON_TESTS := tests/verifier/oracle/python/test_*.py
TEST_PATHS := $(patsubst ./%,%,$(strip $(TEST_FILES)))

# Fixture sources belong to their case, including .go files and nested go.mod files.
CASE_ROOT := tests/cases/testdata
CASE_DIRS := $(dir $(wildcard $(CASE_ROOT)/*/*/*/case.toml))
CASE_INPUTS := $(filter $(addsuffix %,$(CASE_DIRS)),$(TEST_PATHS))
CASE_IDS := $(foreach dir,$(CASE_DIRS),$(if $(filter $(dir)%,$(CASE_INPUTS)),$(patsubst $(CASE_ROOT)/%/,%,$(dir))))
GO_INPUTS := $(filter-out $(CASE_ROOT)/%,$(filter %.go,$(TEST_PATHS)))
UNKNOWN_INPUTS := $(filter-out $(CASE_INPUTS) $(GO_INPUTS) $(NODE_TESTS) $(wildcard $(PYTHON_TESTS)),$(TEST_PATHS))

# Empty or unrecognized selections keep the complete suite.
FOCUSED_TESTS := $(if $(UNKNOWN_INPUTS),,$(TEST_PATHS))

test:
ifeq ($(FOCUSED_TESTS),)
	$(NODE) --test $(NODE_TESTS)
	$(PYTHON) -m unittest discover -s tests/verifier/oracle/python -p 'test_*.py'
	go test -race -count=1 ./...
	cd tests/verifier && go test -race -count=1 ./...
else
ifneq ($(filter $(NODE_TESTS),$(TEST_PATHS)),)
	$(NODE) --test $(filter $(NODE_TESTS),$(TEST_PATHS))
endif
ifneq ($(filter $(wildcard $(PYTHON_TESTS)),$(TEST_PATHS)),)
	$(PYTHON) -m unittest discover -s tests/verifier/oracle/python -p 'test_*.py'
endif
ifneq ($(GO_INPUTS),)
	GO_TEST_SYMBOLS='$(TEST_SYMBOLS)' go run ./tests/testfiles $(GO_INPUTS)
endif
ifneq ($(strip $(CASE_IDS)),)
	@set -e; for id in $(CASE_IDS); do \
		go test -race -count=1 -v ./tests/cases -args -case "$$id"; \
	done
endif
endif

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
RESOURCE_MODE ?= direct
RESOURCE_ROOT ?= $(CURDIR)
measure-resources:
	@go -C tests/verifier run ./cmd/resources -root "$(abspath $(RESOURCE_ROOT))" -level "$(LEVEL)" -mode "$(RESOURCE_MODE)"

setup-typescript-corpus:
	cd tests/verifier/oracle/typescript && npm ci --ignore-scripts --no-audit --no-fund

test-typescript-corpus:
	$(MAKE) test-corpus CORPUS=doctor,pi

test-scheduler: CORPUS = doctor,pi
test-scheduler:
	cd tests/verifier/evaluation && go test -v -run '^TestSchedulerCorpus$$' -count=1 -timeout=20m -node='$(NODE)' -corpus='$(CORPUS)' -report-dir='$(CORPUS_REPORT_DIR)'
