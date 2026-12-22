#!/bin/sh
# Checks that ip2region.xdb is the real data file and not a Git LFS pointer
# (left by a checkout without LFS: actions/checkout needs "lfs: true",
# locally run "git lfs pull"). Run before building the api / consumer.
# The expected values are in ip2region.xdb.expected; when replacing the
# data file, update them (CI also checks them against the LFS pointer).
set -eu
dir=$(cd "$(dirname "$0")" && pwd)
file="$dir/ip2region.xdb"
want_sha=$(awk '$1 == "sha256" {print $2}' "$dir/ip2region.xdb.expected")
want_size=$(awk '$1 == "size" {print $2}' "$dir/ip2region.xdb.expected")
size=$(wc -c < "$file" | tr -d ' ')
if command -v sha256sum >/dev/null 2>&1; then
  sha=$(sha256sum "$file" | cut -d ' ' -f 1)
else
  sha=$(shasum -a 256 "$file" | cut -d ' ' -f 1)
fi
if [ "$size" != "$want_size" ] || [ "$sha" != "$want_sha" ]; then
  echo "ip2region.xdb: size $size, sha256 $sha; want size $want_size, sha256 $want_sha." >&2
  echo "It is probably a Git LFS pointer: fetch the LFS object (git lfs pull / actions/checkout with lfs: true)." >&2
  exit 1
fi
echo "ip2region.xdb ok ($size bytes)"
