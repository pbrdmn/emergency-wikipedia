#!/bin/sh
set -eu

part="${1:-patch}"
case "$part" in
    major|minor|patch) ;;
    *) echo "usage: $0 major|minor|patch" >&2; exit 2 ;;
esac

root="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
file="$root/VERSION"
old="$(tr -d '\r\n' < "$file")"
major="$(printf '%s' "$old" | cut -d. -f1)"
minor="$(printf '%s' "$old" | cut -d. -f2)"
patch="$(printf '%s' "$old" | cut -d. -f3)"
case "$major$minor$patch" in
    *[!0-9]*) echo "VERSION is not plain SemVer: $old" >&2; exit 1 ;;
esac
major="${major:-0}"; minor="${minor:-0}"; patch="${patch:-0}"

case "$part" in
    major) major=$((major + 1)); minor=0; patch=0 ;;
    minor) minor=$((minor + 1)); patch=0 ;;
    patch) patch=$((patch + 1)) ;;
esac

new="$major.$minor.$patch"
printf '%s\n' "$new" > "$file"
echo "VERSION bumped: $old -> $new"
echo "Next: add a CHANGELOG.md entry, run 'make test', commit, and tag v$new."
