# Local verification (GitHub Actions is disabled; this is the merge gate).
# See scripts/verify --help.
.PHONY: verify verify-fast lint lint-changed size-ratchet-test perf-baseline

verify: ## everything the old CI workflows ran
	scripts/verify --full

verify-fast: ## only what this branch touches vs origin/main, plus repo-scanning Go invariants
	scripts/verify --changed

lint: ## gofmt + golangci-lint + repo-scanning Go invariants
	scripts/verify --lint

lint-changed: ## lint only what this branch changed vs origin/main, incl. knip unused exports (workers: use this, not make lint)
	scripts/verify --lint-changed

size-ratchet-test: ## self-test of the file-size ratchet (500 target, 1000 ceiling, numbered names)
	bash scripts/size-ratchet.test.sh

perf-baseline: ## desktop perf baseline into $$TMPDIR (docs/performance/desktop-baseline.md); pass flags with ARGS="..."
	cd frontend && node scripts/perf-baseline.mjs $(ARGS)
