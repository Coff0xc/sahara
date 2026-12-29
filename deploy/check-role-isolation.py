#!/usr/bin/env python3
"""Check resolved Compose role boundaries without printing the resolved secrets."""
import argparse
import ipaddress
import json
from pathlib import Path
import re
import subprocess
from urllib.parse import urlsplit


ROOT = Path(__file__).resolve().parent
SERVICES = {
    "hub": {"control", "ingress"},
    "node": {"sensor", "terminal", "agent", "public-ai"},
    "standalone": {"control", "sensor", "terminal", "aidecoy", "public-ai"},
    "admin": {"access", "gateway", "https"},
}
PRIVATE_KEYS = {
    "TRAP_ADMIN_TOKEN": {"control"}, "TRAP_APPROVER_TOKEN": {"control"},
    "TRAP_AUDIT_KEY": {"control"}, "TRAP_ACCESS_PASSWORD_HASH": {"access"},
    "TRAP_AIDECOY_EVIDENCE_KEY": {"control", "aidecoy"},
    "TRAP_SENSOR_TOKEN": {"control", "sensor", "terminal", "agent", "public-ai"},
    "TRAP_CORRELATION_KEY": {"sensor", "terminal", "agent", "public-ai"},
    "TRAP_EVIDENCE_KEY": {"control", "sensor", "terminal", "agent", "public-ai"},
}
REQUIRED_KEYS = {
    "control": {"TRAP_ADMIN_TOKEN", "TRAP_AUDIT_KEY"},
    "access": {"TRAP_ACCESS_PASSWORD_HASH"}, "aidecoy": {"TRAP_AIDECOY_EVIDENCE_KEY"},
    **dict.fromkeys(("sensor", "terminal", "agent", "public-ai"), {"TRAP_SENSOR_TOKEN", "TRAP_EVIDENCE_KEY"}),
}
PROFILES = {"agent": "internal-agent", "public-ai": "public-ai"}
HOST_ROLES = {"access", "gateway", "https"}
LOOPBACK_PORTS = {"agent": 9090, "control": 9000, "aidecoy": 9083, "public-ai": 9084}
PERSISTENCE = {
    "hub": {"control": "hub-data"},
    "node": {"sensor": "web-data", "terminal": "ssh-data", "agent": "agent-data", "public-ai": "public-ai-data"},
    "standalone": {"control": "control-data", "sensor": "sensor-data", "terminal": "terminal-data",
                   "aidecoy": "ai-data", "public-ai": "public-ai-data"},
    "admin": {"https": "admin-tls"},
}
BRIDGES = {
    "hub": {"edge": "br-sah-edge", "model-egress": "br-sah-model"},
    "node": {"node-egress": "br-sah-node", "agent-egress": "br-sah-agent"},
    "standalone": {"isolated": "br-sah-public", "aidecoy": "br-sah-ai"},
    "admin": {},
}
ATTACHMENTS = {
    "hub": {"control": {"ingestion", "model-egress"}, "ingress": {"ingestion", "edge"}},
    "node": {"agent": {"agent-egress"}, "sensor": {"node-egress"}, "terminal": {"node-egress"}, "public-ai": {"node-egress"}},
    "standalone": {name: {"aidecoy" if name == "aidecoy" else "isolated"}
                   for name in SERVICES["standalone"]},
    "admin": {},
}


def agent_peer_matches_gateway(network, peer):
    blocks = network.get("ipam", {}).get("config", [])
    if len(blocks) != 1 or not peer or peer != blocks[0].get("gateway"):
        return False
    try:
        gateway = ipaddress.ip_address(peer)
        subnet = ipaddress.ip_network(blocks[0].get("subnet", ""))
    except ValueError:
        return False
    return (gateway in subnet and gateway not in (subnet.network_address, subnet.broadcast_address)
            and any(gateway in ipaddress.ip_network(cidr)
                    for cidr in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7")))


def hub_peer_matches_ingress(network, ingress, required_peer, control):
    blocks = network.get("ipam", {}).get("config", [])
    if len(blocks) != 1 or not required_peer:
        return False
    pinned = ingress.get("networks", {}).get("ingestion", {})
    if not isinstance(pinned, dict) or pinned.get("ipv4_address") != required_peer:
        return False
    control_network = control.get("networks", {}).get("ingestion", {})
    if not isinstance(control_network, dict):
        return False
    try:
        address = ipaddress.ip_address(required_peer)
        control_address = ipaddress.ip_address(control_network.get("ipv4_address", ""))
        subnet = ipaddress.ip_network(blocks[0].get("subnet", ""))
    except ValueError:
        return False
    gateway = blocks[0].get("gateway", str(subnet.network_address + 1))
    return (address.version == 4 and address in subnet and str(address) != gateway
            and address not in (subnet.network_address, subnet.broadcast_address)
            and control_address in subnet and str(control_address) != gateway
            and control_address not in (address, subnet.network_address, subnet.broadcast_address)
            and any(address in ipaddress.ip_network(cidr)
                    for cidr in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")))


def pinned_hub(service, control_url):
    try:
        hostname = urlsplit(control_url).hostname
        hosts = service.get("extra_hosts", [])
        if not hostname or len(hosts) != 1:
            return None
        host, _, address = re.split(r"([=:])", hosts[0], maxsplit=1)
        ip = ipaddress.ip_address(address.strip("[]"))
        if (host.lower() != hostname or ip.is_loopback or ip.is_unspecified
                or ip.is_multicast or ip.is_link_local or "%" in address):
            return None
        return ip
    except (ValueError, TypeError):
        return None


def violations(topology, config, active, private_admin):
    services = config["services"]
    if services.keys() != SERVICES[topology]:
        return ["unexpected_service_layout"]
    issues = []
    networks = config.get("networks", {})
    if topology == "hub":
        ingestion = networks.get("ingestion", {})
        if ingestion.get("internal") is not True:
            issues.append("hub_ingestion_network_not_internal")
        peer = services["control"].get("environment", {}).get("TRAP_REQUIRED_PROXY_CIDRS")
        if not hub_peer_matches_ingress(ingestion, services["ingress"], peer, services["control"]):
            issues.append("hub:untrusted_ingress_proxy")
    if topology == "standalone":
        for role in ("control", "public-ai"):
            peer = services[role].get("environment", {}).get("TRAP_MANAGED_PROXY_CIDRS")
            if not agent_peer_matches_gateway(networks.get("isolated", {}), peer):
                issues.append(f"{role}:untrusted_management_bridge_gateway")
        peer = services["aidecoy"].get("environment", {}).get("TRAP_AIDECOY_TRUSTED_PROXY")
        if not agent_peer_matches_gateway(networks.get("aidecoy", {}), peer):
            issues.append("aidecoy:untrusted_bridge_gateway")
    for name, prefix in BRIDGES[topology].items():
        interface = networks.get(name, {}).get("driver_opts", {}).get("com.docker.network.bridge.name", "")
        expected = prefix if topology == "standalone" else prefix + r"[a-z0-9]*"
        if not re.fullmatch(expected, interface) or len(interface) > 15:
            issues.append(f"{name}:unmanaged_bridge")
    pins = set()
    for name, service in sorted(services.items()):
        env = service.get("environment", {})
        identity = "101:101" if name in {"ingress", "gateway"} else "10001:10001"
        if (not service.get("read_only") or service.get("privileged") or service.get("devices")
                or (name != "https" and service.get("user") != identity)
                or set(service.get("cap_drop", [])) != {"ALL"}
                or set(service.get("cap_add", [])) != ({"NET_BIND_SERVICE"} if name == "https" else set())
                or "no-new-privileges:true" not in service.get("security_opt", [])):
            issues.append(f"{name}:container_privilege")
        if (service.get("network_mode") != ("host" if name in HOST_ROLES else None)
                or set(service.get("networks", {})) != ATTACHMENTS[topology].get(name, set())):
            issues.append(f"{name}:network_attachment")
        if name in PROFILES and service.get("profiles") != [PROFILES[name]]:
            issues.append(f"{name}:missing_opt_in_profile")
        if name not in HOST_ROLES and service.get("dns") != ["127.0.0.1"]:
            issues.append(f"{name}:unrestricted_dns")
        if (name == "control" and env.get("TRAP_ALLOW_LEGACY_SENSORS") != "false"
                or any(env.get(key) and name not in roles for key, roles in PRIVATE_KEYS.items())
                or any(not env.get(key) for key in REQUIRED_KEYS.get(name, set()))):
            issues.append(f"{name}:credential_boundary")
        if topology == "node" and (env.get("TRAP_CONTROL_ALLOW_HTTP", "false") != "false"
                                   or not (env.get("TRAP_CONTROL_URL") or "").startswith("https://")):
            issues.append(f"{name}:split_node_requires_tls")
        if topology == "node":
            pins.add(pinned_hub(service, env.get("TRAP_CONTROL_URL") or ""))
            if name == "agent" and not agent_peer_matches_gateway(
                networks.get("agent-egress", {}), env.get("TRAP_AGENT_TRUSTED_PEER")
            ):
                issues.append("agent:untrusted_bridge_gateway")
        if name in LOOPBACK_PORTS:
            ports = [(port.get("host_ip"), port.get("target")) for port in service.get("ports", [])]
            if ports != [("127.0.0.1", LOOPBACK_PORTS[name])]:
                issues.append(f"{name}:internal_port_boundary")
        mounts = service.get("volumes", [])
        expected = PERSISTENCE[topology].get(name)
        data = [mount.get("source") for mount in mounts if mount["target"] == "/data"
                and mount["type"] == "volume" and not mount.get("read_only")]
        if data != ([expected] if expected else []):
            issues.append(f"{name}:state_volume")
        replica = [mount for mount in mounts if mount.get("source") == "control-recovery"]
        if name == "control":
            if (len(replica) != 1 or replica[0].get("target") != "/recovery"
                    or replica[0].get("type") != "volume" or replica[0].get("read_only")
                    or env.get("TRAP_RECOVERY_REPLICA") != "/recovery/control-replica.db"):
                issues.append("control:recovery_volume")
        elif replica:
            issues.append(f"{name}:recovery_volume_exposed")
        if any(not mount.get("read_only") and mount.get("target") != "/data"
               and mount not in replica for mount in mounts):
            issues.append(f"{name}:unexpected_writable_mount")
    if topology == "node" and (None in pins or len(pins) != 1):
        issues.append("node:invalid_hub_pin")
    if topology == "standalone" and not any(
        m["target"] == "/ai-data" and m.get("read_only") and m.get("source") == "ai-data"
        for m in services["control"].get("volumes", [])
    ):
        issues.append("control:ai_journal_must_be_read_only")
    if topology == "admin" and private_admin:
        address = ipaddress.ip_address(services["https"]["environment"]["TRAP_ADMIN_BIND"])
        private_ranges = ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7")
        if not address.is_loopback and not any(address in ipaddress.ip_network(net) for net in private_ranges):
            issues.append("https:management_bind_not_private")
    return sorted(set(issues))


def compose(topology, environment, args):
    result = subprocess.run(
        ["docker", "compose", "--env-file", str(environment), "-f", str(ROOT / f"compose.{topology}.yaml"), *args],
        text=True, capture_output=True, check=True, timeout=30,
    )
    return result.stdout


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("topology", choices=SERVICES)
    parser.add_argument("--env-file", type=Path, required=True)
    parser.add_argument("--private-admin", action="store_true", help="Require a private management HTTPS bind")
    args = parser.parse_args()
    try:
        active = compose(args.topology, args.env_file, ["config", "--services"]).splitlines()
        config = json.loads(compose(args.topology, args.env_file, ["--profile", "*", "config", "--format", "json"]))
        issues = violations(args.topology, config, active, args.private_admin)
    except (ValueError, OSError, KeyError, subprocess.SubprocessError):
        issues = ["compose_configuration_unavailable"]
    print(json.dumps({"topology": args.topology, "status": "failed" if issues else "passed", "violations": issues}))
    return int(bool(issues))


if __name__ == "__main__":
    raise SystemExit(main())
