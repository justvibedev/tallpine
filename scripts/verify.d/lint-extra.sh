# Sourced by scripts/verify: the steps --lint adds after go-lint (size-ratchet, the i18n key check,
# heredoc-guard, the unused-export check on changed frontend files, the frontend typecheck).
# make lint (--lint) runs the whole-tree size-ratchet; --lint-changed (make lint-changed) runs it on changed
# files only and adds the frontend typecheck when frontend files changed (tsgo, same program as tsc).
lint_extra_steps() {
	if [ "$narrow" != 1 ]; then
		step size-ratchet bash scripts/size-ratchet
		step i18n-keys node frontend/scripts/check-i18n-keys.mjs
		return
	fi
	step size-ratchet bash scripts/size-ratchet --changed --base "$base"
	# Changed shell files must pass heredoc-guard before merge (B613). Pass every changed file: the guard
	# applies its own shebang filter, as in its full scan, so no path regex can drift from it.
	local existing
	existing="$(printf '%s\n' "$changes" | while read -r f; do [ -f "$f" ] && echo "$f"; done)"
	# shellcheck disable=SC2086
	[ -z "$existing" ] || step heredoc-guard bash scripts/heredoc-guard.test.sh $existing
	touched "$fe_re" || return 0
	# Unused or misfiled English catalog keys (frontend/scripts/check-i18n-keys.mjs, AGENTS.md i18n).
	step i18n-keys node frontend/scripts/check-i18n-keys.mjs
	# Exports nothing imports, in the changed frontend files only (knip; AGENTS.md dead code).
	local fe_sources
	fe_sources="$(printf '%s\n' "$changes" | grep -E '^frontend/(src|e2e|scripts)/.*\.(ts|tsx|mjs)$' | while read -r f; do [ -f "$f" ] && echo "$f"; done)"
	# shellcheck disable=SC2086
	[ -z "$fe_sources" ] || step unused-exports node frontend/scripts/check-unused-exports.mjs $fe_sources
	if [ -x frontend/node_modules/.bin/tsgo ] && grep -q '"typecheck:fast"' frontend/package.json; then
		step fe-tsgo fe_typecheck npm run -s typecheck:fast -- --incremental false
		step fe-tsgo-e2e fe_typecheck npx tsgo --noEmit -p tsconfig.e2e.json
	else
		step fe-tsc fe_typecheck npm run -s typecheck
		step fe-tsc-e2e fe_typecheck npm run -s typecheck:e2e
	fi
}
