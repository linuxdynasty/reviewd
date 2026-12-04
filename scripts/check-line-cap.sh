#!/usr/bin/env bash
# Enforces the AGENTS.md rule "keep files under 500 lines": a file of 500 lines
# or more fails.
#
# Usage: check-line-cap.sh [repository-root]
#
# Every file git tracks, or would add, is checked. Symlinks are skipped (the
# target is checked where it lives), and so are go.sum, which is generated and
# cannot be split, and binary files, which have no lines to split: those with a
# NUL byte in their first 8000, the test git uses. Exit status: 0 clean, 1 a
# file is too long, 2 nothing to check, 3 a file cannot be read (even if another
# is too long), otherwise that of the command that failed (git outside a
# repository).
set -euo pipefail

cap=500
root=${1:-$(git rev-parse --show-toplevel)}
cd "$root"

list=$(mktemp)
trap 'rm -f "$list"' EXIT
git ls-files -z --cached --others --exclude-standard >"$list"
if [[ ! -s $list ]]; then
	echo "line cap: no files to check in $root" >&2
	exit 2
fi

# binary FILE succeeds when FILE has a NUL byte in its first 8000. LC_ALL=C
# keeps tr from rejecting bytes that are not characters.
binary() {
	local all text
	all=$(head -c 8000 "$1" | wc -c)
	text=$(head -c 8000 "$1" | LC_ALL=C tr -d '\0' | wc -c)
	((text < all))
}

status=0
while IFS= read -r -d '' file; do
	if [[ -L $file || ! -f $file || $file == go.sum ]]; then
		continue
	fi
	if [[ ! -r $file ]]; then
		echo "line cap: $file: cannot read it" >&2
		status=3
		continue
	fi
	# awk counts a last line with no newline, which wc -l does not. The "./"
	# stops awk reading a name that holds "=" as an assignment.
	lines=$(LC_ALL=C awk 'END { print NR }' "./$file")
	if ((lines >= cap)) && ! binary "./$file"; then
		echo "line cap: $file: $lines lines, must be under $cap; split it" >&2
		((status == 3)) || status=1
	fi
done <"$list"
exit "$status"
