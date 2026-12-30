#!/usr/bin/env python3
"""Replace one owned nftables table in a single checked transaction."""
import argparse
import ipaddress
import json
from pathlib import Path
import subprocess


ROOT = Path(__file__).resolve().parent
POLICIES = {
    "egress": ("sahara_egress", "standalone-egress.nft"),
    "host": ("sahara_host", "host-firewall.nft"),
    "split": ("sahara_split", None),
}
SPLIT_BRIDGES = {"node": "br-sah-node*", "agent": "br-sah-agent*", "hub": "br-sah-model*", "ingress": "br-sah-edge*"}


def split_policy(policy):
    if not isinstance(policy, dict) or policy.keys() - {"node", "hub"}:
        raise ValueError("expected a split policy with node and hub destination lists")
    allowed = []
    for role in ("node", "hub"):
        endpoints = policy.get(role, [])
        if not isinstance(endpoints, list) or len(endpoints) > 64:
            raise ValueError("expected at most 64 exact TCP destinations per role")
        for endpoint in endpoints:
            if not isinstance(endpoint, dict) or endpoint.keys() != {"ip", "port"}:
                raise ValueError("expected an ip and port for each split destination")
            address, port = endpoint["ip"], endpoint["port"]
            if not isinstance(address, str) or "%" in address or type(port) is not int or not 1 <= port <= 65535:
                raise ValueError("invalid split TCP destination")
            ip = ipaddress.ip_address(address)
            if ip.is_unspecified or ip.is_multicast or ip.is_loopback or ip.is_link_local:
                raise ValueError("invalid split TCP destination")
            family = "ip" if ip.version == 4 else "ip6"
            for bridge in (("node", "agent") if role == "node" else ("hub",)):
                allowed.append(f'iifname "{SPLIT_BRIDGES[bridge]}" meta l4proto tcp '
                               f'ct original {family} daddr {ip} ct original proto-dst {port} accept')
    bridges = [f'iifname "{bridge}"' for bridge in SPLIT_BRIDGES.values()]
    chains = []
    for hook in ("input", "forward"):
        rules = [f"{bridge} ct state established,related accept" for bridge in bridges]
        if hook == "input":
            rules.extend(f"{bridge} ip6 hoplimit 255 icmpv6 type {{ nd-neighbor-solicit, nd-neighbor-advert }} accept"
                         for bridge in bridges)
        rules.extend(allowed)
        rules.extend(f"{bridge} counter drop" for bridge in bridges)
        chains.append(f"    chain {hook} {{\n        type filter hook {hook} priority -10; policy accept;\n"
                      + "".join(f"        {rule}\n" for rule in rules) + "    }\n")
    return "table inet sahara_split {\n" + "".join(chains) + "}\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("role", choices=POLICIES)
    parser.add_argument("--policy", type=Path, help="Split-topology JSON destination allowlist")
    parser.add_argument("--management-cidr", type=ipaddress.IPv4Network, help="Allowed management clients for host SSH and HTTPS")
    parser.add_argument("--render", action="store_true", help="Print the policy without applying it")
    args = parser.parse_args()
    if args.policy and args.role != "split":
        parser.error("--policy is for the split topology")
    if args.role == "host":
        if not args.management_cidr or not args.management_cidr.prefixlen or args.management_cidr.is_multicast:
            parser.error("host requires an explicit management IPv4 network, not a wildcard")
    elif args.management_cidr:
        parser.error("--management-cidr is for the host policy")
    table, filename = POLICIES[args.role]
    try:
        rules = (ROOT / filename).read_text() if filename else split_policy(
            json.loads(args.policy.read_text()) if args.policy else {}
        )
    except (ValueError, OSError):
        parser.error("cannot read a valid network policy")
    if args.role == "host":
        if rules.count("# management-ingress") != 1:
            parser.error("host firewall template missing management rule")
        rules = rules.replace("# management-ingress",
                              f"ip saddr {args.management_cidr} tcp dport {{22, 443}} ct state new accept")
    if args.render:
        print(rules, end="")
        return
    exists = subprocess.run(["nft", "list", "table", "inet", table], stdout=subprocess.DEVNULL,
                            stderr=subprocess.DEVNULL, check=False).returncode == 0
    transaction = (f"delete table inet {table}\n" if exists else "") + rules
    subprocess.run(["nft", "--check", "-f", "-"], input=transaction, text=True, check=True)
    subprocess.run(["nft", "-f", "-"], input=transaction, text=True, check=True)


if __name__ == "__main__":
    main()
