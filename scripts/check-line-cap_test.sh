#!/usr/bin/env bash
# Tests the contract of check-line-cap.sh against throwaway repositories.
set -euo pipefail

gate="$(cd "$(dirname "$0")" && pwd)/check-line-cap.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
failures=0

# lines N FILE writes N newline-terminated lines to FILE.
lines() { awk -v n="$1" 'BEGIN { for (i = 0; i < n; i++) print "x" }' >"$2"; }

# fresh NAME makes an empty repository and prints its path.
fresh() {
	git init -q "$tmp/$1"
	printf '%s\n' "$tmp/$1"
}

# expect NAME STATUS DIR [TEXT...] runs the gate on DIR and checks its exit
# status and that the output holds every TEXT.
expect() {
	local name=$1 want=$2 dir=$3 got=0 out text missing=''
	shift 3
	out=$(bash "$gate" "$dir" 2>&1) || got=$?
	for text in "$@"; do
		[[ $out == *"$text"* ]] || missing=$text
	done
	if [[ $got -ne $want || $missing != "" ]]; then
		printf 'FAIL %s: exit %d want %d, output: %s\n' "$name" "$got" "$want" "$out"
		failures=$((failures + 1))
	else
		printf 'ok   %s\n' "$name"
	fi
}

d=$(fresh under)
lines 499 "$d/a.go"
expect "499 lines pass" 0 "$d"

d=$(fresh at)
lines 500 "$d/a.go"
expect "500 lines fail" 1 "$d" "a.go: 500 lines"

d=$(fresh unterminated)
lines 499 "$d/a.go"
printf 'last' >>"$d/a.go"
expect "an unterminated last line counts" 1 "$d" "a.go: 500 lines"

d=$(fresh tracked)
mkdir "$d/sub dir"
lines 600 "$d/sub dir/long = name.md"
git -C "$d" add -A
expect "tracked non-Go file with spaces fails" 1 "$d" "sub dir/long = name.md: 600 lines"

d=$(fresh several)
lines 500 "$d/a.go"
lines 500 "$d/b.go"
expect "every offender is named" 1 "$d" "a.go: 500 lines" "b.go: 500 lines"

d=$(fresh exempt)
lines 900 "$d/go.sum"
lines 900 "$d/ignored.log"
printf 'ignored.log\n' >"$d/.gitignore"
lines 900 "$tmp/outside"
ln -s "$tmp/outside" "$d/link"
lines 1 "$d/a.go"
expect "go.sum, ignored files and symlinks are skipped" 0 "$d"

# binary FILE writes 600 lines after a NUL byte.
binary() {
	printf '\0' >"$1"
	awk 'BEGIN { for (i = 0; i < 600; i++) print "x" }' >>"$1"
}

d=$(fresh binary)
binary "$d/tracked.png"
git -C "$d" add -A
binary "$d/untracked.png"
lines 1 "$d/a.go"
expect "binary files are skipped" 0 "$d"
lines 500 "$d/long.go"
expect "a long text file beside binaries fails" 1 "$d" "long.go: 500 lines"

# Root reads a file of any mode, so there is nothing to test as root.
if (($(id -u) == 0)); then
	echo "skip unreadable files: running as root"
else
	d=$(fresh unreadable)
	lines 1 "$d/secret.go"
	chmod 000 "$d/secret.go"
	expect "an unreadable file has its own status" 3 "$d" "secret.go: cannot read it"
	lines 500 "$d/long.go"
	expect "unreadable outranks too long" 3 "$d" "secret.go: cannot read it"
	expect "a long file is still named" 3 "$d" "long.go: 500 lines"
	# The status holds when the long file is read after the unreadable one.
	lines 500 "$d/z.go"
	expect "a later long file does not lower the status" 3 "$d" "z.go: 500 lines"

	# A tracked file under a directory with no search permission cannot even
	# be looked up, which must not read as "deleted".
	d=$(fresh unsearchable)
	mkdir -p "$d/sub dir/deeper"
	lines 600 "$d/sub dir/deeper/long.go"
	lines 1 "$d/a.go"
	git -C "$d" add -A
	for mode in 600 000; do
		chmod "$mode" "$d/sub dir"
		expect "a tracked file under a mode $mode directory is unreadable" 3 "$d" "sub dir/deeper/long.go: cannot read it"
		chmod 700 "$d/sub dir"
	done
fi

# git still lists a tracked file that is gone from the work tree, with or
# without its directory.
d=$(fresh deleted)
mkdir "$d/sub"
lines 1 "$d/sub/gone.go"
lines 1 "$d/gone.go"
lines 1 "$d/a.go"
git -C "$d" add -A
rm -r "$d/sub" "$d/gone.go"
expect "deleted tracked files are skipped" 0 "$d"

d=$(fresh empty)
expect "a repository with no files is an error" 2 "$d"

mkdir "$tmp/plain"
GIT_CEILING_DIRECTORIES="$tmp" expect "a directory outside git is an error" 128 "$tmp/plain"

if ((failures > 0)); then
	printf '%d failed\n' "$failures"
	exit 1
fi
