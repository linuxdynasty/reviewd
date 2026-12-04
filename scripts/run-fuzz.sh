#!/usr/bin/env bash
# Fuzzes the code that handles untrusted input, one target at a time: go test
# fuzzes one target of one package per run. go test exits 0 when -fuzz matches no
# function, so each target is first looked up by its whole name, and a renamed or
# mistyped one fails here in place of passing without being fuzzed.
#
# Usage: run-fuzz.sh [repository-root]
#
# FUZZTIME sets the -fuzztime of each target (default 10s). A new target needs
# its line below and in run-fuzz_test.sh.
#
# Exit status: 0 every target was fuzzed and passed. 1 a target is missing. A go
# command that fails, listing a package's targets or fuzzing one, gives the
# script its status, which can also be 1. A failed listing prints what go wrote
# and names the package it could not list.
set -euo pipefail

root=${1:-$(cd "$(dirname "$0")/.." && pwd)}
cd "$root"
fuzztime=${FUZZTIME:-10s}

# fuzz PACKAGE TARGET
fuzz() {
	local package=$1 target=$2 listed status=0
	# -list runs the test binary, whose output go puts on stdout.
	listed=$(go test -race -timeout 120s -list "^$target\$" "$package") || status=$?
	if ((status != 0)); then
		printf '%s\n' "$listed" >&2
		echo "fuzz: cannot list the fuzz targets of $package" >&2
		exit "$status"
	fi
	# -list prints each match on a line of its own, then the package result.
	if [[ $'\n'$listed$'\n' != *$'\n'"$target"$'\n'* ]]; then
		echo "fuzz: $package has no fuzz target $target" >&2
		exit 1
	fi
	go test -race -timeout 120s -run '^$' -fuzz "^$target\$" -fuzztime="$fuzztime" "$package"
}

fuzz ./internal/findings FuzzParseAll
fuzz ./internal/findings FuzzParseDiff
fuzz ./internal/poster FuzzDefuse
fuzz ./internal/poster FuzzLeaksText
