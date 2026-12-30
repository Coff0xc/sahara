#!/usr/bin/env bash
# Disposable, explicitly synthetic, local OpenLDAP contract. No real directory
# endpoint or credential is accepted as input to this fixture.
set -euo pipefail
umask 077
test "$(id -u)" -ne 0
test -n "${RUNNER_TEMP:-}"
root=$(mktemp -d "$RUNNER_TEMP/sahara-ldap-fixture-XXXXXXXX")
pid=""
cleanup() {
  if [[ -n "$pid" ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  if [[ "$root" == "$RUNNER_TEMP"/sahara-ldap-fixture-* ]]; then
    rm -rf -- "$root"
  fi
}
trap cleanup EXIT

for tool in /usr/sbin/slapd /usr/sbin/slapadd /usr/sbin/slappasswd /usr/sbin/slaptest /usr/bin/ldapsearch; do
  test -x "$tool"
done
dpkg-query -W -f='${Package} ${Version}\n' slapd ldap-utils
go version
mkdir -- "$root/data" "$root/tmp"
export TMPDIR="$root/tmp"

# Keep all generated keys and service credentials in the disposable directory.
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=Sahara isolated LDAP CA' \
  -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' \
  -keyout "$root/ca.key" -out "$root/ca.pem" > "$root/cert.log" 2>&1
openssl req -new -newkey rsa:2048 -nodes -subj '/CN=127.0.0.1' \
  -keyout "$root/server.key" -out "$root/server.csr" >> "$root/cert.log" 2>&1
cat > "$root/server.ext" <<'EOF'
basicConstraints=CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=IP:127.0.0.1
EOF
openssl x509 -req -in "$root/server.csr" -CA "$root/ca.pem" -CAkey "$root/ca.key" \
  -CAcreateserial -days 1 -extfile "$root/server.ext" -out "$root/server.pem" >> "$root/cert.log" 2>&1
printf '%s' "$(openssl rand -hex 24)" > "$root/admin.secret"
printf '%s' "$(openssl rand -hex 24)" > "$root/service.secret"
admin_hash=$(/usr/sbin/slappasswd -T "$root/admin.secret")
service_hash=$(/usr/sbin/slappasswd -T "$root/service.secret")

base='dc=sahara,dc=test'
admin_dn="cn=fixture-admin,$base"
service_dn="uid=review-service,ou=people,$base"
group_dn="cn=fixture-auditors,ou=roles,$base"
cat > "$root/slapd.conf" <<EOF
include /etc/ldap/schema/core.schema
include /etc/ldap/schema/cosine.schema
include /etc/ldap/schema/inetorgperson.schema
pidfile $root/slapd.pid
argsfile $root/slapd.args
modulepath /usr/lib/ldap
moduleload back_mdb
TLSCACertificateFile $root/ca.pem
TLSCertificateFile $root/server.pem
TLSCertificateKeyFile $root/server.key
database mdb
maxsize 10485760
suffix "$base"
rootdn "$admin_dn"
rootpw $admin_hash
directory $root/data
access to dn.exact="$service_dn" attrs=userPassword
  by anonymous auth
  by * none
EOF
# Each read allowlist item is a fixed, synthetic fixture DN. The service
# cannot enumerate the suffix, read a password, or mutate an entry.
for name in active disabled nonmember unknown; do
  cat >> "$root/slapd.conf" <<EOF
access to dn.exact="uid=$name,ou=people,$base" attrs=entry,entryUUID,employeeType
  by dn.exact="$service_dn" read
  by * none
access to dn.exact="uid=$name,ou=people,$base" attrs=objectClass
  by dn.exact="$service_dn" search
  by * none
EOF
done
cat >> "$root/slapd.conf" <<EOF
access to dn.exact="$group_dn" attrs=entry,entryUUID,member
  by dn.exact="$service_dn" compare
  by * none
access to * by * none
EOF

cat > "$root/synthetic.ldif" <<EOF
dn: $base
objectClass: top
objectClass: dcObject
objectClass: organization
dc: sahara
o: synthetic local fixture

dn: ou=people,$base
objectClass: organizationalUnit
ou: people

dn: ou=roles,$base
objectClass: organizationalUnit
ou: roles

dn: $service_dn
objectClass: inetOrgPerson
uid: review-service
cn: fixture review service
sn: fixture
userPassword: $service_hash

dn: uid=active,ou=people,$base
objectClass: inetOrgPerson
uid: active
cn: synthetic active
sn: fixture
employeeType: active

dn: uid=disabled,ou=people,$base
objectClass: inetOrgPerson
uid: disabled
cn: synthetic disabled application status
sn: fixture
employeeType: disabled

dn: uid=nonmember,ou=people,$base
objectClass: inetOrgPerson
uid: nonmember
cn: synthetic nonmember
sn: fixture
employeeType: active

dn: uid=unknown,ou=people,$base
objectClass: inetOrgPerson
uid: unknown
cn: synthetic unknown state
sn: fixture

dn: uid=unreadable,ou=people,$base
objectClass: inetOrgPerson
uid: unreadable
cn: synthetic unreadable
sn: fixture
employeeType: active

dn: $group_dn
objectClass: groupOfNames
cn: fixture-auditors
member: uid=active,ou=people,$base
member: uid=disabled,ou=people,$base
member: uid=unknown,ou=people,$base
EOF
/usr/sbin/slapadd -f "$root/slapd.conf" -l "$root/synthetic.ldif" > "$root/load.log" 2>&1
diagnostic() {
  # Only a sanitized excerpt from the disposable fixture is public; retain
  # neither credentials, identifiers, absolute paths, nor directory replies.
  python3 -B - "$root" <<'PY'
import pathlib, re, sys
root = pathlib.Path(sys.argv[1])
for name in ("config.log", "server.log", "readiness.err"):
    path = root / name
    if not path.exists():
        continue
    lines = path.read_text(errors="replace").splitlines()
    selected = []
    for line in lines:
        if not re.search(r"error|fail|denied|cannot|unable|TLS|slapd|mdb|invalid", line, re.I):
            continue
        if re.search(r"\b(BIND|SRCH|CMP|ADD|MOD|DEL|MODRDN)\b|password|credential|secret|-----BEGIN .*PRIVATE KEY-----", line, re.I):
            continue
        line = line.replace(str(root), "[fixture]")
        line = re.sub(r'(?i)(?:uid|cn|ou|dc)=[^\s"]+', "[fixture-id]", line)
        line = re.sub(r'\{[A-Z0-9]+\}[A-Za-z0-9+/=]+', "[redacted]", line)
        selected.append("".join(c for c in line if c.isprintable())[:240])
    for line in selected[-12:]:
        print(f"{name}: {line}")
PY
}
if ! /usr/sbin/slaptest -f "$root/slapd.conf" -u > "$root/config.log" 2>&1; then
  echo 'isolated OpenLDAP configuration validation failed' >&2
  diagnostic
  exit 1
fi
port=$(python3 -B - <<'PY'
import socket
with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
    s.bind(("127.0.0.1", 0))
    print(s.getsockname()[1])
PY
)
endpoint="ldaps://127.0.0.1:$port"
# The synthetic fixture needs only a handful of sockets. A bounded descriptor
# limit avoids allocating a runner-sized connection table. Stats logging is
# private; no packet or credential logging is enabled.
(
  current_limit=$(ulimit -n)
  if [[ "$current_limit" == unlimited || "$current_limit" -gt 2048 ]]; then ulimit -n 2048; fi
  exec /usr/sbin/slapd -f "$root/slapd.conf" -h "$endpoint" -d stats
) > "$root/server.log" 2>&1 &
pid=$!
export LDAPTLS_CACERT="$root/ca.pem" LDAPTLS_REQCERT=demand
ready=0
for _ in $(seq 1 25); do
  kill -0 "$pid" 2>/dev/null || break
  if /usr/bin/ldapsearch -x -LLL -o nettimeout=2 -z 1 -l 2 -H "$endpoint" -D "$service_dn" -y "$root/service.secret" \
      -b "uid=active,ou=people,$base" -s base '(objectClass=*)' entryUUID employeeType > "$root/readiness.ldif" 2> "$root/readiness.err"; then
    if grep -qx 'employeeType: active' "$root/readiness.ldif"; then
      ready=1
      break
    fi
  fi
  sleep 1
done
if [[ "$ready" != 1 ]]; then
  echo 'isolated LDAPS fixture did not become ready' >&2
  if kill -0 "$pid" 2>/dev/null; then
    echo 'OpenLDAP fixture process remained alive'
  else
    startup_status=0
    wait "$pid" || startup_status=$?
    pid=""
    echo "OpenLDAP fixture process exit=$startup_status"
  fi
  diagnostic
  exit 1
fi

# The independent fixture owner reads only the exact named entries from the
# actual directory to obtain its generated stable IDs. No directory listing
# or unspecific filter is used.
read_uuid() {
  local dn=$1 target=$2
  /usr/bin/ldapsearch -x -LLL -o nettimeout=2 -z 1 -l 2 -H "$endpoint" -D "$admin_dn" -y "$root/admin.secret" \
    -b "$dn" -s base '(objectClass=*)' entryUUID > "$root/$target.ldif" 2> "$root/$target.err"
  awk '/^entryUUID: /{print $2; n++} END{if (n!=1) exit 1}' "$root/$target.ldif" > "$root/$target.uuid"
}
for name in active disabled nonmember unknown unreadable; do
  read_uuid "uid=$name,ou=people,$base" "$name"
done
read_uuid "$group_dn" group
python3 -B - "$root" "$endpoint" "$service_dn" "$group_dn" <<'PY'
import json, pathlib, sys, uuid
root, endpoint, service, group_dn = sys.argv[1:]
root = pathlib.Path(root)
def read_id(name):
    return str(uuid.UUID((root / (name + ".uuid")).read_text().strip()))
fixture = {"endpoint": endpoint, "ca": str(root / "ca.pem"), "secret": str(root / "service.secret"), "bind_dn": service,
           "group": {"dn": group_dn, "uuid": read_id("group")},
           "targets": {name: {"dn": f"uid={name},ou=people,dc=sahara,dc=test", "uuid": read_id(name)}
                       for name in ("active", "disabled", "nonmember", "unknown", "unreadable")}}
(root / "fixture.json").write_text(json.dumps(fixture), encoding="utf-8")
PY
export SAHARA_LDAP_TEST_FIXTURE="$root/fixture.json"
export SAHARA_LDAP_TEST_BINARY="$root/sahara"
go build -trimpath -o "$SAHARA_LDAP_TEST_BINARY" ./cmd/sahara
python3 -B scripts/check-release-notices.py "$SAHARA_LDAP_TEST_BINARY"
go test -json -count=1 -timeout=5m ./internal/app -run '^TestDirectoryLDAP(BeforeConnection|RealLoopback)$' | tee "$root/result.jsonl"
python3 -B - "$root/result.jsonl" <<'PY'
import json, pathlib, sys
events = [json.loads(line) for line in pathlib.Path(sys.argv[1]).read_text().splitlines() if line.startswith("{")]
for test in ("TestDirectoryLDAPBeforeConnection", "TestDirectoryLDAPRealLoopback"):
    if not any(event.get("Test") == test and event.get("Action") == "pass" for event in events):
        raise SystemExit("required actual contract did not pass: " + test)
print("confirmed both local authorization and real loopback LDAPS contracts passed")
PY
python3 -B - "$root/server.log" "$root/fixture.json" <<'PY'
import json, pathlib, re, sys
lines = pathlib.Path(sys.argv[1]).read_text(errors="replace").splitlines()
fixture = json.loads(pathlib.Path(sys.argv[2]).read_text())
approved_objects = {target["dn"].casefold() for target in fixture["targets"].values()} | {fixture["group"]["dn"].casefold()}
approved_compares = {fixture["group"]["dn"].casefold(): {"entryuuid", "member"},
                     "cn=missing-fixture-group,dc=sahara,dc=test": {"entryuuid"}}
searches = [line for line in lines if re.search(r"\bSRCH base=", line)]
compares = [line for line in lines if re.search(r"\bCMP dn=", line)]
writes = [line for line in lines if re.search(r"\b(?:ADD dn=|MOD dn=|DEL dn=|MODRDN dn=)", line)]
if not searches or any(not re.search(r"\bscope=0\b", line) for line in searches) or not compares or writes:
    raise SystemExit("actual directory operation scope or read-only contract was not verified")
for line in searches:
    found = re.search(r'\bSRCH base="([^"]+)"', line)
    if not found or found.group(1).casefold() not in approved_objects:
        raise SystemExit("unexpected search object in real directory log")
for line in compares:
    found = re.search(r'\bCMP dn="([^"]+)" attr="([^"]+)"', line)
    if not found or found.group(2).casefold() not in approved_compares.get(found.group(1).casefold(), set()):
        raise SystemExit("unexpected comparison object or attribute in real directory log")
print(f"directory-side confirmation: {len(searches)} base-object searches, {len(compares)} compares, {len(writes)} directory writes")
PY
go test -count=1 -timeout=5m -v ./internal/control -run '^TestManagedOperatorHTTP$'
