#!/bin/sh
# point-formula.sh TAG COMMIT FORMULA
#
# Rewrites the Homebrew formula FORMULA so it builds the release tagged TAG,
# whose commit is COMMIT. Homebrew checks that the tag still points at that
# commit before it builds.
#
# It only edits the file. The "Homebrew formula" job in workflows/ci.yml
# works out the tag and the commit, runs this on Formula/mash.rb in a
# checkout of upsertco/homebrew-tap, and commits the result there.
set -eu

fail() {
	echo "point-formula: $1" >&2
	exit 1
}

[ $# -eq 3 ] || fail "usage: point-formula.sh TAG COMMIT FORMULA"
tag=$1
commit=$2
formula=$3

# Both values go into a sed script, so they may hold only what they should.
echo "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' ||
	fail "not a release tag (want v1.2.3): $tag"
echo "$commit" | grep -Eq '^[0-9a-f]{40}$' ||
	fail "not a full commit id (want 40 hex digits): $commit"
[ -f "$formula" ] || fail "no such formula: $formula"

new=$(mktemp)
trap 'rm -f "$new"' EXIT
sed -E \
	-e "s/^( +tag: +)\"[^\"]*\"/\\1\"$tag\"/" \
	-e "s/^( +revision: +)\"[^\"]*\"/\\1\"$commit\"/" \
	"$formula" >"$new"

# If the formula's layout changed and a line no longer matches, say so here
# and leave the file alone, not half rewritten.
grep -Eq "^ +tag: +\"$tag\"" "$new" ||
	fail "$formula has no tag: line to rewrite"
grep -Eq "^ +revision: +\"$commit\"" "$new" ||
	fail "$formula has no revision: line to rewrite"

cat "$new" >"$formula"
