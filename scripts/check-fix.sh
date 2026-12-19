#!/usr/bin/env bash
set -euo pipefail
# Include untracked work and remove dependence on the state of the Git index.
source scripts/scratch.sh
mkdir "$scratch/before"
tar --exclude='./.git' --exclude='./dist' --exclude='./.gocache' --exclude='./.market' \
    --exclude='./.env*' --exclude='./cache' --exclude='./config.json' -cf - . |
    tar -xf - -C "$scratch/before"
cp -R "$scratch/before" "$scratch/after"
(cd "$scratch/after" && GOWORK=off go fix ./... && GOWORK=off go fix -tags=e2e ./test/e2e/...)
diff -ru "$scratch/before" "$scratch/after"
