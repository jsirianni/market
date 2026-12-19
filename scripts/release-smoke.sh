#!/usr/bin/env bash
set -euo pipefail
source scripts/scratch.sh
dist=dist/release
(cd "$dist" && sha256sum --check checksums.txt)
docs=(README.md CONFIGURATION.md DATA.md METHODOLOGY.md PROVIDERS.md TESTING.md)
expected=$(printf '%s\n' market "${docs[@]}" | LC_ALL=C sort)
for arch in amd64 arm64; do
    archives=("$dist"/market_*_linux_"$arch".tar.gz)
    [[ ${#archives[@]} == 1 && -f ${archives[0]} ]]
    archive=${archives[0]}
    grep -Fqx "$(cd "$dist" && sha256sum "$(basename "$archive")")" "$dist/checksums.txt"
    [[ $(tar -tzf "$archive" | LC_ALL=C sort) == "$expected" ]]
    out="$scratch/$arch"
    mkdir "$out"
    tar -xzf "$archive" -C "$out"
    [[ -x "$out/market" ]]
    for file in "${docs[@]}"; do
        cmp "$file" "$out/$file"
    done
    metadata=$(go version -m "$out/market")
    for field in GOARCH="$arch" GOOS=linux CGO_ENABLED=0 -trimpath=true; do
        grep -Fq -- "$field" <<< "$metadata"
    done
    case "$(uname -s)-$(uname -m)-$arch" in
        Linux-x86_64-amd64|Linux-aarch64-arm64) runner="" ;;
        Linux-*-amd64) runner=qemu-x86_64 ;;
        Linux-*-arm64) runner=qemu-aarch64 ;;
        *) echo "Use Linux with qemu-user to run Linux release archives." >&2; exit 1 ;;
    esac
    bash scripts/smoke.sh "$out/market" "$runner"
done
