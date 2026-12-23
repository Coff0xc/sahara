#!/usr/bin/env bash
set -euo pipefail
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
archive=${1:-$stage/source.tar.gz}
if [ $# -eq 0 ]; then
    python3 scripts/package-source.py --output "$archive"
fi
mkdir "$stage/source"
tar -xzf "$archive" -C "$stage/source"
cd "$stage/source"
export GOPROXY=off CGO_ENABLED=0
for target in cmd/sahara cmd/sahara-gateway cmd/sahara-guest cmd/sahara-hivm deploy/workflow-init; do
    go build -buildvcs=false -mod=readonly -o "$stage/${target##*/}" "./$target"
done
python3 scripts/check-release-notices.py "$stage/sahara" "$stage/sahara-gateway"
