#!/usr/bin/env bash
set -euo pipefail
export GOFLAGS= GOWORK=off CGO_ENABLED=0
unset GOCOVERDIR

bash scripts/check-go-version.sh
dir=dist/coverage
mkdir -p "$dir"
go list -json ./... > "$dir/packages.json"
checker=(go run ./internal/tools/covercheck -packages "$dir/packages.json")
"${checker[@]}" -overlay > "$dir/production.json"
go test -count=1 -overlay="$dir/production.json" -covermode=atomic -coverprofile="$dir/expected.out" ./...
go test -count=1 -run='^Test' -covermode=atomic -coverprofile="$dir/unit.out" ./...
"${checker[@]}" -expected "$dir/expected.out" -actual "$dir/unit.out"
echo "All production statements have unit coverage."
