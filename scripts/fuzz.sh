#!/usr/bin/env bash
set -euo pipefail
targets=(FuzzParseThreshold FuzzParseConfiguration FuzzCompanyFacts FuzzSECSubmissions
         FuzzGroupedPrices FuzzSplitEvents FuzzNormalizePeriods FuzzCoverageProfile)
packages=$(go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./...)
declare -A seen=()
for package in $packages; do
    names=$(go test -list '^Fuzz' "$package")
    while read -r name; do
        [[ $name =~ ^Fuzz[[:alnum:]_]+$ ]] || continue
        seen[$name]=1
        echo "Fuzzing $package/$name"
        go test -count=1 -run='^$' -fuzz="^$name$" -fuzztime=15s -parallel=2 "$package"
    done <<< "$names"
done
for required in "${targets[@]}"; do
    if [[ -z ${seen[$required]:-} ]]; then
        echo "Missing fuzz target $required" >&2
        exit 1
    fi
done
