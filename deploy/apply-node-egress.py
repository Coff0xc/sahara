#!/usr/bin/env python3
"""Apply the fail-closed egress policy for distributed Sahara node bridges."""
import ipaddress
import os
import re
import subprocess

TABLE = "sahara_node_egress"
BRIDGES = ("br-sah-node", "br-sah-agent")
PUBLISHED_PORTS = (8080, 2222, 9084, 9090)


def normalize_bridges(bridges: tuple[str, ...]) -> tuple[str, ...]:
    if not bridges or any(not re.fullmatch(r"[A-Za-z0-9_.-]{1,15}", name) for name in bridges):
        raise ValueError("bridge names must be nonempty Linux interface names of at most 15 characters")
    if len(set(bridges)) != len(bridges):
        raise ValueError("bridge names must be unique")
    return bridges


def render_policy(
    hub_ip: str, hub_port: int, bridges: tuple[str, ...] = BRIDGES
) -> str:
    address = ipaddress.ip_address(hub_ip)
    if address.is_loopback or address.is_unspecified or address.is_multicast or address.is_link_local or "%" in hub_ip:
        raise ValueError("hub IP must be a unicast non-loopback address")
    if isinstance(hub_port, bool) or not isinstance(hub_port, int) or not 1 <= hub_port <= 65535:
        raise ValueError("hub port must be between 1 and 65535")

    bridges = normalize_bridges(bridges)
    bridge_set = "{ " + ", ".join(f'"{bridge}"' for bridge in bridges) + " }"
    family = "ip" if address.version == 4 else "ip6"
    listener_ports = "{ " + ", ".join(str(port) for port in PUBLISHED_PORTS) + " }"
    return f"""table inet {TABLE} {{
    chain forward {{
        type filter hook forward priority -10; policy accept;
        iifname {bridge_set} {family} daddr {address} tcp dport {hub_port} accept
        iifname {bridge_set} ct state established ct status dnat tcp sport {listener_ports} accept
        oifname {bridge_set} ct state established,related accept
        oifname {bridge_set} ct status dnat tcp dport {listener_ports} accept
        iifname {bridge_set} counter drop
        oifname {bridge_set} counter drop
    }}
    chain input {{
        type filter hook input priority -10; policy accept;
        iifname {bridge_set} ct state established ct direction reply tcp sport {listener_ports} accept
        iifname {bridge_set} counter drop
    }}
}}
"""


def apply_policy(hub_ip: str, hub_port: int, bridges: tuple[str, ...] = BRIDGES) -> None:
    body = render_policy(hub_ip, hub_port, bridges)
    exists = subprocess.run(
        ["nft", "list", "table", "inet", TABLE],
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False,
    ).returncode == 0
    transaction = (f"delete table inet {TABLE}\n" if exists else "") + body
    subprocess.run(["nft", "--check", "-f", "-"], input=transaction, text=True, check=True)
    subprocess.run(["nft", "-f", "-"], input=transaction, text=True, check=True)


def main() -> None:
    hub_ip = os.environ.get("SAHARA_NODE_HUB_IP", "")
    raw_port = os.environ.get("SAHARA_NODE_HUB_PORT", "")
    bridges = tuple(os.environ.get("SAHARA_NODE_BRIDGES", ",".join(BRIDGES)).split(","))
    try:
        hub_port = int(raw_port, 10)
        apply_policy(hub_ip, hub_port, bridges)
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        raise SystemExit(f"node egress policy not applied: {error}") from error


if __name__ == "__main__":
    main()
