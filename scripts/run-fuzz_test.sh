#!/usr/bin/env bash
# Tests the contract of run-fuzz.sh against a throwaway module that holds
# trivial targets of the same names in the same packages. The targets are written
# out here rather than read from the script, so that one lost or mistyped there is
# noticed. A new target needs its lines here.
#
# Usage: run-fuzz_test.sh
#
# Exit status: 0 the contract holds, 1 it does not.
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/run-fuzz.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
failures=0

# The module needs nothing but the installed toolchain. A few executions show
# that a target is fuzzed. By default a -race binary sleeps for a second before
# it exits, which finds nothing in these trivial targets.
export GOTOOLCHAIN=local GOPROXY=off GOWORK=off FUZZTIME=20x GORACE=atexit_sleep_ms=0

targets=(FuzzParseAll FuzzParseDiff FuzzDefuse FuzzLeaksText)

# write_module [TARGET HOW] writes the module with every target passing, except
# that TARGET is renamed or fails, as HOW says.
write_module() {
	local changed=${1:-} how=${2:-} target package name body
	rm -rf "$tmp/repo"
	mkdir -p "$tmp/repo/internal/findings" "$tmp/repo/internal/poster"
	printf 'module example.com/fuzzed\n\ngo 1.22\n' >"$tmp/repo/go.mod"
	for target in "${targets[@]}"; do
		case $target in
		FuzzParse*) package=findings ;;
		*) package=poster ;;
		esac
		name=$target
		body=''
		if [[ $target == "$changed" ]]; then
			case $how in
			renamed) name=${target}Renamed ;;
			failing) body="t.Error(\"planted in $target\")" ;;
			esac
		fi
		printf 'package %s\n\nimport "testing"\n\nfunc %s(f *testing.F) {\n\tf.Add("x")\n\tf.Fuzz(func(t *testing.T, s string) { %s })\n}\n' \
			"$package" "$name" "$body" >"$tmp/repo/internal/$package/${target}_test.go"
	done
}

# expect NAME STATUS TEXT... runs the script on the module and checks its exit
# status and that the output holds every TEXT.
expect() {
	local name=$1 want=$2 got=0 out text missing=''
	shift 2
	out=$(bash "$script" "$tmp/repo" 2>&1) || got=$?
	for text in "$@"; do
		[[ $out == *"$text"* ]] || missing=$text
	done
	if [[ $got -ne $want || $missing != "" ]]; then
		printf 'FAIL %s: exit %d want %d, missing "%s", output:\n%s\n' "$name" "$got" "$want" "$missing" "$out"
		failures=$((failures + 1))
	else
		printf 'ok   %s\n' "$name"
	fi
}

write_module
expect "every target present is fuzzed" 0 "fuzz: elapsed:"

for target in "${targets[@]}"; do
	write_module "$target" renamed
	expect "a renamed $target fails" 1 "has no fuzz target $target"
	write_module "$target" failing
	expect "a failing $target fails" 1 "planted in $target"
done

write_module
echo 'func broken() { nope() }' >>"$tmp/repo/internal/findings/FuzzParseAll_test.go"
expect "a package that does not compile fails" 1 "undefined: nope"

# go test -list runs the test binary, so one that fails there has listed nothing.
write_module
echo 'func init() { panic("planted init panic") }' >>"$tmp/repo/internal/findings/FuzzParseAll_test.go"
expect "a test binary that panics at start fails" 1 "planted init panic" \
	"fuzz: cannot list the fuzz targets of ./internal/findings"

# go exits 1 for each failure above, so a stub shows that its status is passed on.
write_module
mkdir "$tmp/bin"
printf '#!/bin/sh\necho "stub go output"\nexit 3\n' >"$tmp/bin/go"
chmod +x "$tmp/bin/go"
PATH="$tmp/bin:$PATH" expect "a failed listing keeps the status of go" 3 "stub go output" \
	"fuzz: cannot list the fuzz targets of ./internal/findings"

write_module
rm -r "$tmp/repo/internal/poster"
expect "a missing package fails" 1 "internal/poster"

if ((failures > 0)); then
	printf '%d failed\n' "$failures"
	exit 1
fi
