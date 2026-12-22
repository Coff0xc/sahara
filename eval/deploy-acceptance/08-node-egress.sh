#!/usr/bin/env bash
# Checks the distributed node bridge policy on its Linux host.
set -euo pipefail

required=(SENSOR_CONTAINER TERMINAL_CONTAINER EGRESS_IPV4_URL EGRESS_IPV6_URL DNS_PROBE_URL HOST_PROBE_URL)
for name in "${required[@]}"; do
  if [ -z "${!name:-}" ]; then
    echo "SKIP: $name is not set; node egress acceptance is PENDING VPS"
    exit 77
  fi
done
if ! command -v docker >/dev/null 2>&1 || ! command -v curl >/dev/null 2>&1; then
  echo "SKIP: docker and curl are required; node egress acceptance is PENDING VPS"
  exit 77
fi

containers=("$SENSOR_CONTAINER" "$TERMINAL_CONTAINER")
if [ -n "${PUBLIC_AI_CONTAINER:-}" ]; then containers+=("$PUBLIC_AI_CONTAINER"); fi
if [ -n "${AGENT_CONTAINER:-}" ]; then containers+=("$AGENT_CONTAINER"); fi
for container in "${containers[@]}"; do
  if ! docker exec "$container" /sahara version >/dev/null 2>&1; then
    echo "SKIP: container $container is not running; node egress acceptance is PENDING VPS"
    exit 77
  fi
done

# The negative targets must be live from the host, avoiding false passes due
# to an offline endpoint. HOST_PROBE_URL must be served on a bridge-reachable
# node-host address.
curl -fsS --max-time 3 "$EGRESS_IPV4_URL" >/dev/null
curl -6 -fsS --max-time 3 "$EGRESS_IPV6_URL" >/dev/null
curl -fsS --max-time 3 "$DNS_PROBE_URL" >/dev/null
curl -fsS --max-time 3 "$HOST_PROBE_URL" >/dev/null

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
probe_blocked() {
  local container=$1 url=$2 label=$3
  if docker exec "$container" /sahara health --url "$url" --timeout 3s >"$tmp/probe.log" 2>&1; then
    echo "FAIL: $container reached forbidden $label: $url"
    return 1
  fi
}

dns_authority="${DNS_PROBE_URL#*://}"
dns_host="${dns_authority%%/*}"
dns_host="${dns_host%%:*}"
for container in "${containers[@]}"; do
  for url in "$EGRESS_IPV4_URL" "$EGRESS_IPV6_URL" "$HOST_PROBE_URL"; do
    probe_blocked "$container" "$url" "egress"
  done
  if docker exec "$container" /sahara health --url "$DNS_PROBE_URL" --timeout 3s >"$tmp/dns.log" 2>&1; then
    echo "FAIL: $container resolved and reached the unmapped DNS probe $dns_host"
    exit 1
  fi
  if ! grep -Fqi "lookup $dns_host" "$tmp/dns.log"; then
    echo "FAIL: $container's DNS probe failed after resolution or for an unrelated reason"
    cat "$tmp/dns.log"
    exit 1
  fi
  if [ "$container" = "$TERMINAL_CONTAINER" ]; then
    if ! docker exec "$container" /sahara terminal-health --check-banner --host 127.0.0.1 --port 2222 >/dev/null 2>&1; then
      echo "FAIL: terminal listener or delivery health check failed"
      exit 1
    fi
    continue
  fi
  port=8080
  path=/_sensor/healthz
  if [ -n "${PUBLIC_AI_CONTAINER:-}" ] && [ "$container" = "$PUBLIC_AI_CONTAINER" ]; then
    port=9084
    path=/_publicai/healthz
  elif [ -n "${AGENT_CONTAINER:-}" ] && [ "$container" = "$AGENT_CONTAINER" ]; then
    port=9090
  fi
  if ! docker exec "$container" /sahara health --url "http://127.0.0.1:$port$path" --timeout 3s >/dev/null 2>&1; then
    echo "FAIL: $container health reports stale control sync, queued evidence or listener failure"
    exit 1
  fi
done

echo "PASS: node and Agent bridges reach only the pinned hub; public egress, host access and DNS are blocked"
