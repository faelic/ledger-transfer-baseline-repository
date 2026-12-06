#!/usr/bin/env bash
set -euo pipefail
command -v sqlc >/dev/null || { echo 'sqlc is required' >&2; exit 1; }
root="$(cd "$(dirname "$0")/.." && pwd)"
generated_dir="$(mktemp -d)"
trap 'rm -rf "$generated_dir"' EXIT
mkdir -p "$generated_dir/db"
cp -R "$root/db/migration" "$root/db/query" "$generated_dir/db/"
cp "$root/sqlc.yaml" "$generated_dir/sqlc.yaml"
sqlc generate -f "$generated_dir/sqlc.yaml"
for generated_file in "$generated_dir"/db/sqlc/*.go; do
  diff -u "$root/db/sqlc/$(basename "$generated_file")" "$generated_file"
done
