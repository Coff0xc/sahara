#!/usr/bin/env bash
# Dedicated, disposable official Elasticsearch receiver. No existing
# service, credential, index, or other host is used.
set -euo pipefail
umask 077
image='docker.elastic.co/elasticsearch/elasticsearch@sha256:beaab57f947877e072cb4eae7e15d1238e7b686efd367a3165230986c3f6d18a'
work=$(mktemp -d "${RUNNER_TEMP:-/tmp}/sahara-elastic-contract-XXXXXXXX")
container="sahara-elastic-${RANDOM}-${RANDOM}"
cleanup() {
  docker rm -f "$container" >/dev/null 2>&1 || true
  if [[ -d "$work" && "$(basename "$work")" == sahara-elastic-contract-* ]]; then
    rm -rf -- "$work"
  fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM

mkdir -m 0700 "$work/client" "$work/tmp"
# The mounted directory is readable inside this one unprivileged container.
# Its enclosing host directory remains private, and these keys are ephemeral.
mkdir -m 0755 "$work/certs"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=Sahara disposable Elastic CA' \
  -keyout "$work/ca.key" -out "$work/certs/ca.crt" >/dev/null 2>&1
openssl req -new -newkey rsa:2048 -nodes -subj '/CN=localhost' \
  -keyout "$work/certs/server.key" -out "$work/server.csr" >/dev/null 2>&1
printf '%s\n' 'subjectAltName=DNS:localhost,IP:127.0.0.1' 'extendedKeyUsage=serverAuth,clientAuth' > "$work/extensions.cnf"
openssl x509 -req -days 1 -in "$work/server.csr" -CA "$work/certs/ca.crt" \
  -CAkey "$work/ca.key" -CAcreateserial -extfile "$work/extensions.cnf" \
  -out "$work/certs/server.crt" >/dev/null 2>&1
chmod 0644 "$work/certs/ca.crt" "$work/certs/server.crt" "$work/certs/server.key"
install -m 0600 "$work/certs/ca.crt" "$work/client/receiver.pem"
openssl rand -hex 24 > "$work/password"
chmod 0644 "$work/password"
printf 'machine 127.0.0.1 login elastic password %s\n' "$(<"$work/password")" > "$work/client/netrc"

docker pull "$image"
docker image inspect --format 'image={{.Id}} repository_digests={{json .RepoDigests}}' "$image"
if (( $(sysctl -n vm.max_map_count) < 1048576 )); then
  sudo sysctl -w vm.max_map_count=1048576
fi
docker run -d --name "$container" --memory 2g --cpus 2 \
  -p 127.0.0.1::9200 \
  --mount "type=bind,source=$work/certs,destination=/usr/share/elasticsearch/config/sahara-certs,readonly" \
  --mount "type=bind,source=$work/password,destination=/run/sahara-password,readonly" \
  -e ELASTIC_PASSWORD_FILE=/run/sahara-password \
  -e ES_JAVA_OPTS='-Xms512m -Xmx512m' \
  -e node.name=sahara-elastic-contract -e cluster.name=sahara-elastic-contract \
  -e discovery.type=single-node -e http.host=0.0.0.0 \
  -e xpack.security.enabled=true -e xpack.security.enrollment.enabled=false \
  -e xpack.security.autoconfiguration.enabled=false \
  -e xpack.security.http.ssl.enabled=true \
  -e xpack.security.http.ssl.key=sahara-certs/server.key \
  -e xpack.security.http.ssl.certificate=sahara-certs/server.crt \
  -e xpack.security.http.ssl.certificate_authorities=sahara-certs/ca.crt \
  -e xpack.security.transport.ssl.enabled=true \
  -e xpack.security.transport.ssl.verification_mode=certificate \
  -e xpack.security.transport.ssl.key=sahara-certs/server.key \
  -e xpack.security.transport.ssl.certificate=sahara-certs/server.crt \
  -e xpack.security.transport.ssl.certificate_authorities=sahara-certs/ca.crt \
  "$image" >/dev/null

binding=$(docker port "$container" 9200/tcp)
[[ "$binding" =~ ^127\.0\.0\.1:[0-9]+$ ]]
origin="https://$binding"
ready=false
for ((i=0; i<90; i++)); do
  if curl --silent --fail --max-time 4 --netrc-file "$work/client/netrc" --cacert "$work/client/receiver.pem" \
    "$origin/_cluster/health?wait_for_status=yellow&timeout=2s" >/dev/null; then
    ready=true
    break
  fi
  [[ "$(docker inspect --format '{{.State.Running}}' "$container")" == true ]] || break
  sleep 2
done
if [[ "$ready" != true ]]; then
  printf '%s\n' 'Disposable Elasticsearch HTTPS fixture did not become ready.' >&2
  docker inspect --format 'state={{.State.Status}} exit={{.State.ExitCode}}' "$container" >&2
  # Do not publish fixture-generated credentials even in a start failure.
  docker logs --tail 60 "$container" 2>&1 | python3 -c 'import sys; secret=open(sys.argv[1]).read().strip(); print(sys.stdin.read().replace(secret,"[fixture secret]"))' "$work/password" >&2
  exit 1
fi
printf 'fixture=%s tls=verified version=8.19.27\n' "$binding"
export SAHARA_ELASTIC_CONTRACT=1
export SAHARA_ELASTIC_ORIGIN="$origin"
export SAHARA_ELASTIC_PASSWORD_FILE="$work/password"
export SAHARA_ELASTIC_CA_FILE="$work/client/receiver.pem"
export TMPDIR="$work/tmp"
go test -count=1 -timeout=8m -run '^TestElasticActualReceiverContract$' -v ./internal/app
