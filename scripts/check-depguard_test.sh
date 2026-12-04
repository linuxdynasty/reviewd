#!/usr/bin/env bash
# Tests that the depguard rules in .golangci.yml fire. A lint run is green on a
# clean tree whether or not a rule still works, so this copies the Go code,
# requires golangci-lint to pass on the copy, plants every denied import, and
# requires depguard to name each one under its rule. The lists below are written
# out rather than read from the config, so that a rule, a package or a files
# glob that is lost or mistyped there is noticed. A new rule or package needs its
# line here.
#
# Usage: check-depguard_test.sh [repository-root]
#
# Run it with the golangci-lint version pinned in .github/workflows/ci.yml. Exit
# status: 0 every rule fires, 1 a rule did not or the clean copy does not pass,
# 2 golangci-lint is not on PATH.
set -euo pipefail

root=${1:-$(cd "$(dirname "$0")/.." && pwd)}
if ! command -v golangci-lint >/dev/null; then
	echo "depguard test: golangci-lint is not on PATH" >&2
	exit 2
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
copy=$tmp/repo
mkdir "$copy"
cp -R "$root/go.mod" "$root/go.sum" "$root/.golangci.yml" "$root/cmd" "$root/internal" "$copy/"

# lint runs the repository's own configuration on the copy. Its cache is private,
# so no result for another tree is reused.
lint() {
	(cd "$copy" && GOLANGCI_LINT_CACHE="$tmp/cache" golangci-lint run --allow-parallel-runners ./... 2>&1)
}

if ! out=$(lint); then
	printf 'FAIL the tree must lint clean before anything is planted:\n%s\n' "$out"
	exit 1
fi
echo "ok   the clean tree passes"

module=github.com/linuxdynasty/reviewd

# seed FILE PACKAGE IMPORT... writes a file of blank imports into the copy.
seed() {
	local file=$copy/$1 package=$2 import
	shift 2
	{
		printf 'package %s\n\n' "$package"
		for import in "$@"; do
			printf 'import _ "%s"\n' "$import"
		done
	} >"$file"
}

engine=(
	"$module/internal/github"
	"$module/internal/workspace"
	"$module/internal/logguard"
	"$module/internal/poster"
	"$module/internal/packet"
)
# app imports engine, so only an external test package can import it without a
# cycle, which would stop the lint before depguard ran.
engine_test=("$module/internal/app")
findings=(os os/exec syscall io/ioutil path/filepath)

seed internal/engine/zz_depguard_seed.go engine "${engine[@]}"
seed internal/engine/zz_depguard_seed_test.go engine_test "${engine_test[@]}"
seed internal/findings/zz_depguard_seed.go findings "${findings[@]}"

status=0
out=$(lint) || status=$?
failures=0

# expect RULE FILE IMPORT... checks that depguard refused each import in FILE
# under RULE.
expect() {
	local rule=$1 file=$2 import
	shift 2
	for import in "$@"; do
		# A quoted pattern matches literally; the stars span the position and
		# the reason.
		if [[ $out == *"$file:"*": import '$import' is not allowed from list '$rule':"* ]]; then
			printf 'ok   %s refuses %s\n' "$rule" "$import"
		else
			printf 'FAIL %s did not refuse %s in %s\n' "$rule" "$import" "$file"
			failures=$((failures + 1))
		fi
	done
}

expect engine-holds-no-token internal/engine/zz_depguard_seed.go "${engine[@]}"
expect engine-holds-no-token internal/engine/zz_depguard_seed_test.go "${engine_test[@]}"
expect findings-is-pure internal/findings/zz_depguard_seed.go "${findings[@]}"

if ((status != 1)); then
	printf 'FAIL golangci-lint exited %d on the planted imports, want 1\n' "$status"
	failures=$((failures + 1))
fi
if ((failures > 0)); then
	printf '%d failed; golangci-lint said:\n%s\n' "$failures" "$out"
	exit 1
fi
