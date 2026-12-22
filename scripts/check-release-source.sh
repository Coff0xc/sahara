#!/usr/bin/env bash
set -euo pipefail
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
python3 scripts/package-source.py --output "$stage/source.tar.gz"
mkdir "$stage/source"
tar -xzf "$stage/source.tar.gz" -C "$stage/source"
cd "$stage/source"
export GOPROXY=off CGO_ENABLED=0
for target in cmd/sahara cmd/sahara-gateway cmd/sahara-guest cmd/sahara-hivm deploy/workflow-init; do
    go build -buildvcs=false -mod=readonly -o "$stage/${target##*/}" "./$target"
done
python3 scripts/check-release-notices.py "$stage/sahara" "$stage/sahara-gateway"
