#!/usr/bin/env bash
# Source in a script running at the repository root with errexit enabled.
mkdir -p dist
workspace=$(pwd -P)
if [[ $(cd dist && pwd -P) != "$workspace/dist" ]]; then
    echo "dist must be a real directory inside the checkout" >&2
    exit 1
fi
scratch=$(mktemp -d "$workspace/dist/.verify.XXXXXXXX")
cleanup_scratch() {
    local resolved
    resolved=$(cd "$scratch" && pwd -P) || return
    [[ "$resolved" == "$workspace"/dist/.verify.???????? ]] || return 1
    rm -rf -- "$resolved"
}
trap cleanup_scratch EXIT
