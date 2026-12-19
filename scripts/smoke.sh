#!/usr/bin/env bash
set -euo pipefail
source scripts/scratch.sh
bash scripts/check-go-version.sh "$1"
unset MASSIVE_API_KEY MARKET_SEC_USER_AGENT MARKET_CONFIG MARKET_FIXTURE_SEC MARKET_FIXTURE_MASSIVE MARKET_FIXTURE_NOW
export HOME="$scratch" XDG_CONFIG_HOME="$scratch" XDG_CACHE_HOME="$scratch"
export APPDATA="$scratch" LOCALAPPDATA="$scratch" MARKET_CACHE_DIR="$scratch/cache"
runner=()
if [[ -n ${2:-} ]]; then
    runner=("$2")
fi
version=$("${runner[@]}" "$1" version)
screen=$("${runner[@]}" "$1" screen --demo)
company=$("${runner[@]}" "$1" company SYNB --demo)
override=$("${runner[@]}" "$1" screen --demo --max-pe 16)
if [[ $version != *market* || $screen != *SYNA* || $screen == *SYNB* ||
      $company != *SYNB* || ${company,,} != *reject* || $override != *SYNB* ]]; then
    echo "Unexpected version or demo results for $1" >&2
    printf '%s\n' "$version" "$screen" "$company" "$override" >&2
    exit 1
fi
echo "Smoke tests passed for $1 ($version)"
