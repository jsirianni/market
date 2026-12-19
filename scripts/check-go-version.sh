#!/usr/bin/env bash
set -euo pipefail
expected=$(awk '$1 == "go" { sub(/\r$/, "", $2); print "go" $2 }' go.mod)
actual=$(go env GOVERSION | tr -d '\r')
if [[ $# -gt 0 ]]; then
    actual=$(go version "$1" | awk '{ sub(/\r$/, "", $NF); print $NF }')
fi
if [[ -z "$expected" || "$expected" != "$actual" ]]; then
    echo "Expected $expected from go.mod, got $actual for ${1:-go}" >&2
    exit 1
fi
