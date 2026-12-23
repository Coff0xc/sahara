#!/usr/bin/env bash
# Run inside a fresh network namespace. Uses no external endpoints.
set -euo pipefail
[[ $(ip -o link show | wc -l) -eq 1 ]]
work=$(mktemp -d)
unshare --net bash -c 'echo ready > "$1"; exec sleep infinity' _ "$work/node" &
node=$!
unshare --net bash -c 'echo ready > "$1"; exec sleep infinity' _ "$work/remote" &
remote=$!
processes=("$node" "$remote")
trap 'kill "${processes[@]}" 2>/dev/null || true; wait || true; rm -rf -- "$work"' EXIT
wait_ready() {
    local status=$1
    for _ in {1..50}; do
        if test -s "$status" && grep -qx ready "$status"; then return; fi
        sleep 0.1
    done
    return 1
}
wait_ready "$work/node"
wait_ready "$work/remote"
make_link() {
    local bridge=$1 peer=$2 network=$3
    ip link add "$bridge" type veth peer name peer0 netns "$peer"
    ip address add "$network.1/24" dev "$bridge"
    ip link set "$bridge" up
    nsenter --target "$peer" --net ip address add "$network.2/24" dev peer0
    nsenter --target "$peer" --net ip link set peer0 up
    nsenter --target "$peer" --net ip route add default via "$network.1"
}
make_link br-sah-node0 "$node" 192.0.2
make_link service0 "$remote" 198.51.100
ip -6 addr add 2001:db8:2::1/64 dev br-sah-node0 nodad
nsenter --target "$node" --net ip -6 addr add 2001:db8:2::2/64 dev peer0 nodad
sysctl -qw net.ipv4.ip_forward=1

listen() {
    exec python3 -u - "$@" <<'PY'
import socket
import sys

with socket.create_server((sys.argv[1], 8043), family=int(sys.argv[2])) as server:
    print("ready", flush=True)
    while True:
        connection, _ = server.accept()
        with connection:
            connection.sendall(b"ready")
PY
}
declare -f listen > "$work/listen.sh"
bash -c 'source "$1"; listen 192.0.2.1 2' _ "$work/listen.sh" > "$work/input" &
processes+=("$!")
bash -c 'source "$1"; listen 2001:db8:2::1 10' _ "$work/listen.sh" > "$work/ipv6" &
processes+=("$!")
nsenter --target "$remote" --net bash -c 'source "$1"; listen 198.51.100.2 2' _ "$work/listen.sh" > "$work/forward" &
processes+=("$!")
for ready in "$work/input" "$work/ipv6" "$work/forward"; do
    wait_ready "$ready"
done

probe() {
    nsenter --target "$node" --net python3 - "$@" <<'PY'
import socket
import sys

endpoint, expected = sys.argv[1:]
try:
    with socket.create_connection((endpoint, 8043), timeout=1.0) as connection:
        allowed = connection.recv(5) == b"ready"
except TimeoutError:
    allowed = False
if allowed != (expected == "allow"):
    sys.exit(f"unexpected egress result for {endpoint}, expected {expected}")
print(f"{endpoint}: {expected}")
PY
}

# Verify the responders are reachable before applying policy.
probe 192.0.2.1 allow
probe 198.51.100.2 allow
probe 2001:db8:2::1 allow
printf '%s\n' '{"node":[{"ip":"198.51.100.2","port":8043}]}' > "$work/split.json"
python3 deploy/apply-network-policy.py split --policy "$work/split.json"
probe 192.0.2.1 deny
probe 198.51.100.2 allow
probe 2001:db8:2::1 deny
printf '%s\n' '{"node":[{"ip":"2001:db8:2::1","port":8043}]}' > "$work/split.json"
python3 deploy/apply-network-policy.py split --policy "$work/split.json"
probe 2001:db8:2::1 allow
python3 deploy/apply-network-policy.py split
probe 198.51.100.2 deny

# Repeat on the standalone public bridge, which has no external allowlist.
ip link set br-sah-node0 down
ip link set br-sah-node0 name br-sah-public
ip link set br-sah-public up
probe 198.51.100.2 allow
python3 deploy/apply-network-policy.py egress
probe 198.51.100.2 deny
probe 192.0.2.1 deny
