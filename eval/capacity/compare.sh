#!/usr/bin/env bash
# Build two binaries and run them sequentially against the same synthetic fixture.
set -euo pipefail

if [[ $# != 1 ]]; then
  echo "Usage: eval/capacity/compare.sh OUTPUT_DIRECTORY" >&2
  exit 2
fi
repo=$(git rev-parse --show-toplevel)
mkdir -p "$1"
output=$(cd "$1" && pwd)
tmp=$(mktemp -d)
clean() {
  git -C "$repo" worktree remove --force "$tmp/baseline" 2>/dev/null || true
  rm -rf "$tmp"
}
trap clean EXIT
read -r baseline < "$repo/scripts/schema-15.commit"
[[ "$baseline" =~ ^[a-f0-9]{40}$ ]]
git -C "$repo" merge-base --is-ancestor "$baseline" HEAD
git -C "$repo" worktree add --detach "$tmp/baseline" "$baseline"
mkdir -p "$tmp/baseline/eval/capacity"
cp "$repo"/eval/capacity/*.go "$tmp/baseline/eval/capacity/"
cp "$repo/internal/store/write_wait.go" "$tmp/baseline/internal/store/"
# The historical binary only exercises the unprotected baseline.
sed -i.bak '/cfg.RecoveryReplica =/d' "$tmp/baseline/eval/capacity/main.go"
# Apply the same measuring instrumentation without changing the old queries.
python3 - "$tmp/baseline/internal/store/store.go" <<'PY'
from pathlib import Path
import sys

path = Path(sys.argv[1])
source = path.read_text()
old = """	value.writeMu.Lock()
	defer value.writeMu.Unlock()
	tx, err := value.DB.BeginTx(ctx, &sql.TxOptions{})
"""
new = """	queued := time.Now()
	value.writeMu.Lock()
	acquired := time.Now()
	defer value.writeMu.Unlock()
	tx, err := value.DB.BeginTx(ctx, &sql.TxOptions{})
	value.lockWaitNanos.Add(uint64(acquired.Sub(queued)))
	value.beginWaitNanos.Add(uint64(time.Since(acquired)))
	value.writeStarts.Add(1)
"""
assert source.count(old) == 1 and source.count("writeMu  sync.Mutex") == 1
path.write_text(source.replace(old, new).replace('"sync"', '"sync"\n\t"sync/atomic"').replace(
    "writeMu  sync.Mutex",
    "writeMu  sync.Mutex\n\tlockWaitNanos atomic.Uint64\n\tbeginWaitNanos atomic.Uint64\n\twriteStarts atomic.Uint64",
))
PY
(cd "$tmp/baseline" && go build -o "$tmp/baseline-bin" ./eval/capacity)
(cd "$repo" && go build -o "$tmp/current-bin" ./eval/capacity)
anchor=$(date +%s)
GOMAXPROCS=4 "$tmp/baseline-bin" -anchor "$anchor" > "$output/baseline.jsonl"
GOMAXPROCS=4 "$tmp/current-bin" -anchor "$anchor" > "$output/current.jsonl"
GOMAXPROCS=4 "$tmp/current-bin" -recovery 1000 > "$output/recovery.json"
