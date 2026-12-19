#!/usr/bin/env bash
set -euo pipefail
export GOPROXY=off GOSUMDB=off
unset GOCOVERDIR
suite=(go test -tags=e2e -count=1 ./test/e2e/...)
if [[ $(uname -s) != Linux ]]; then
    echo "Linux is required for isolated end-to-end verification. See TESTING.md for the portable mock run." >&2
    exit 1
fi
if unshare --user --map-root-user --net true 2>/dev/null; then
    exec unshare --user --map-root-user --net bash -ec 'ip link set lo up; exec "$@"' bash "${suite[@]}"
fi
# Some hosts restrict unprivileged user namespaces. Restrict elevated work to
# setting up loopback and drop back to the caller before running any Go code.
exec sudo -n unshare --net bash -ec '
    ip link set lo up
    exec setpriv --reuid="$1" --regid="$2" --init-groups env HOME="$3" PATH="$4" GOPROXY=off GOSUMDB=off "${@:5}"
' bash "$(id -u)" "$(id -g)" "$HOME" "$PATH" "${suite[@]}"
