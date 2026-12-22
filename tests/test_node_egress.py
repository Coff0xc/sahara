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
