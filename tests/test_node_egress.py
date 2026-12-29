import importlib.util
import ipaddress
from pathlib import Path

import pytest

SCRIPT = Path(__file__).resolve().parents[1] / "deploy" / "apply-node-egress.py"
SPEC = importlib.util.spec_from_file_location("node_egress_policy", SCRIPT)
node_egress = importlib.util.module_from_spec(SPEC)
assert SPEC.loader is not None
SPEC.loader.exec_module(node_egress)


@pytest.mark.parametrize(
    ("hub_ip", "family_expression"),
    [("203.0.113.7", "ip daddr 203.0.113.7"), ("2001:db8::7", "ip6 daddr 2001:db8::7")],
)
def test_policy_allows_only_hub_and_required_dnat_ports(hub_ip, family_expression):
    policy = node_egress.render_policy(hub_ip, 9443)
    bridges = '{ "br-sah-node", "br-sah-agent" }'
    assert family_expression + " tcp dport 9443 accept" in policy
    assert '"br-sah-node"' in policy and '"br-sah-agent"' in policy
    assert "ct status dnat tcp dport { 8080, 2222, 9084, 9090 } accept" in policy
    assert f"iifname {bridges} counter drop" in policy
    assert f"oifname {bridges} counter drop" in policy
    assert "chain input" in policy and f"iifname {bridges} counter drop" in policy


@pytest.mark.parametrize(
    "hub_ip",
    [
        "not-an-ip",
        "127.0.0.1",
        str(ipaddress.IPv4Address(0)),
        "224.0.0.1",
        "::1",
    ],
)
def test_policy_rejects_nonremote_or_nonunicast_hub_ip(hub_ip):
    with pytest.raises(ValueError):
        node_egress.render_policy(hub_ip, 9443)


@pytest.mark.parametrize("hub_port", [0, 65536, -1, True, "9443"])
def test_policy_rejects_invalid_hub_port(hub_port):
    with pytest.raises(ValueError):
        node_egress.render_policy("203.0.113.7", hub_port)


def test_policy_accepts_custom_unique_bridge_names_for_cohosted_lab_nodes():
    policy = node_egress.render_policy(
        "203.0.113.7", 9443, ("br-test-a", "br-agent-a")
    )
    assert '{ "br-test-a", "br-agent-a" }' in policy


@pytest.mark.parametrize("bridges", [("bad interface",), ("b" * 16,), ("same", "same")])
def test_policy_rejects_invalid_bridge_names(bridges):
    with pytest.raises(ValueError):
        node_egress.render_policy("203.0.113.7", 9443, bridges)


def load_deploy_script(name):
    spec = importlib.util.spec_from_file_location(name, SCRIPT.with_name(name + ".py"))
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_agent_bridge_shares_only_the_node_allowlist():
    policy = load_deploy_script("apply-network-policy").split_policy({
        "node": [{"ip": "192.0.2.8", "port": 9443}],
        "hub": [{"ip": "192.0.2.9", "port": 443}],
    })
    agent = [line for line in policy.splitlines() if '"br-sah-agent*"' in line]
    assert sum("counter drop" in line for line in agent) == 2
    assert sum("daddr 192.0.2.8 ct original proto-dst 9443 accept" in line for line in agent) == 2
    assert not any("192.0.2.9" in line for line in agent)


def test_role_check_requires_the_exact_private_bridge_gateway():
    roles = load_deploy_script("check-role-isolation")
    block = {"gateway": "172.30.82.1", "subnet": "172.30.82.0/24"}
    network = {"ipam": {"config": [block]}}
    assert roles.agent_peer_matches_gateway(network, "172.30.82.1")
    assert not roles.agent_peer_matches_gateway(network, "172.30.82.2")
    assert not roles.agent_peer_matches_gateway({}, None)
    for address in ("127.0.0.1", "172.30.82.255", "10.0.0.1", "invalid"):
        block["gateway"] = address
        assert not roles.agent_peer_matches_gateway(network, address)


def test_role_check_matches_hub_pin_to_control_url():
    roles = load_deploy_script("check-role-isolation")
    url = "https://hub.example.test:9443"
    for pin in ("hub.example.test=192.0.2.1", "hub.example.test:192.0.2.1"):
        assert roles.pinned_hub({"extra_hosts": [pin]}, url) == ipaddress.ip_address("192.0.2.1")
    for pin in ("other.test=192.0.2.1", "hub.example.test=127.0.0.1", "hub.example.test=::1"):
        assert roles.pinned_hub({"extra_hosts": [pin]}, url) is None
    assert roles.pinned_hub({}, url) is None


def test_role_check_requires_exact_dedicated_ingress_address():
    roles = load_deploy_script("check-role-isolation")
    network = {"ipam": {"config": [{"subnet": "172.30.83.0/24"}]}}
    ingress = {"networks": {"ingestion": {"ipv4_address": "172.30.83.2"}}}
    control = {"networks": {"ingestion": {"ipv4_address": "172.30.83.3"}}}
    assert roles.hub_peer_matches_ingress(network, ingress, "172.30.83.2", control)
    assert not roles.hub_peer_matches_ingress(network, ingress, "172.30.83.2", ingress)
    assert not roles.hub_peer_matches_ingress(network, ingress, "172.30.83.2", {})
    for candidate in ("172.30.83.0/24", "172.30.83.1", "invalid", None):
        assert not roles.hub_peer_matches_ingress(network, ingress, candidate, control)
