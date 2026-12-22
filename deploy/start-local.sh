#!/usr/bin/env bash
# Run from a trusted directory containing the sahara binary. No external binds.
set -euo pipefail
umask 077
[[ $# == 1 ]] || { echo "usage: ./start-local.sh STATE_DIRECTORY" >&2; exit 2; }
root="$(cd "$1" && pwd -P)"
exe="$PWD/sahara"
[[ -x "$exe" && -s "$root/control/data/control.db" ]] || { echo "missing binary or initialized pilot database" >&2; exit 1; }
for role in control sensor terminal; do
  [[ -s "$root/$role/.env" ]] || { echo "missing $role/.env" >&2; exit 1; }
done
children=()
stop_pilot() {
  trap - EXIT INT TERM
  for ((i=${#children[@]}-1; i>=0; i--)); do
    kill -TERM "${children[$i]}" 2>/dev/null || true
    wait "${children[$i]}" 2>/dev/null || true
  done
}
trap stop_pilot EXIT
trap 'exit 0' INT TERM
launch_role() {
  (cd "$root/$1" && exec env -i "$exe" serve "$1" --host 127.0.0.1 --port "$2") &
  children+=("$!")
}
launch_role control 19000
ready=0
for ((i=0;i<30;i++)); do
  sleep 1
  kill -0 "${children[0]}" || exit 1
  if env -i "$exe" health --url http://127.0.0.1:19000/readyz >/dev/null 2>&1; then
    ready=1
    break
  fi
done
[[ "$ready" == 1 ]] || { echo "control unavailable" >&2; exit 1; }
launch_role sensor 18080
launch_role terminal 12222
echo "Console http://127.0.0.1:19000   HTTP 127.0.0.1:18080   SSH 127.0.0.1:12222"
wait -n
exit 1
