"""Exercise the shipped Compose files against disposable Linux containers."""

import asyncio
import base64
import ipaddress
import json
import os
import secrets
import shutil
import socket
import ssl
import subprocess
import time
import uuid
from datetime import UTC, datetime, timedelta
from pathlib import Path

import asyncssh
import httpx
import pytest
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import NameOID

from sahara.evidence import verify_report
from sahara.mcp import PROTOCOL_VERSION

pytestmark = pytest.mark.skipif(
    os.environ.get("RUN_CONTAINER_TESTS") != "1",
    reason="Set RUN_CONTAINER_TESTS=1 with Docker running",
)
ROOT = Path(__file__).resolve().parents[1]
IMAGE = os.environ.get("SAHARA_ACCEPTANCE_IMAGE", "sahara:2.0.0")


def free_port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def certificates(directory):
    hub, node = directory / "hub-certs", directory / "node-certs"
    hub.mkdir()
    node.mkdir()
    # Only these synthetic certificate mounts need to be traversable by
    # container UIDs. The fixture directory containing credentials stays private.
    hub.chmod(0o755)
    node.chmod(0o755)
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "Disposable Compose test")])
    certificate = (
        x509.CertificateBuilder()
        .subject_name(name)
        .issuer_name(name)
        .public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(datetime.now(UTC) - timedelta(minutes=5))
        .not_valid_after(datetime.now(UTC) + timedelta(days=2))
        .add_extension(x509.BasicConstraints(ca=True, path_length=0), critical=True)
        .add_extension(
            x509.SubjectAlternativeName(
                [
                    x509.DNSName("host.docker.internal"),
                    x509.DNSName("ingress"),
                    x509.DNSName("localhost"),
                    x509.IPAddress(ipaddress.ip_address("127.0.0.1")),
                ]
            ),
            critical=False,
        )
        .sign(key, hashes.SHA256())
    )
    (hub / "server.key").write_bytes(
        key.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.NoEncryption(),
        )
    )
    (hub / "server.key").chmod(0o644)  # Disposable test key, readable by nginx UID 101.
    (hub / "server.crt").write_bytes(certificate.public_bytes(serialization.Encoding.PEM))
    (node / "ca.crt").write_bytes(certificate.public_bytes(serialization.Encoding.PEM))
    (hub / "server.crt").chmod(0o644)
    (node / "ca.crt").chmod(0o644)
    return hub, node


def compose(project, env_file, compose_file, *args, override=None, check=True):
    command = [
        "docker",
        "compose",
        "-p",
        project,
        "--env-file",
        str(env_file),
        "-f",
        str(ROOT / "deploy" / compose_file),
    ]
    if compose_file == "compose.standalone.yaml":
        command = [
            "sh", str(ROOT / "deploy" / "standalone-compose.sh"),
            "--env-file", str(env_file), "-p", project,
        ]
    if override:
        command.extend(["-f", str(override)])
    result = subprocess.run(  # noqa: S603 - argv contains only generated test fixtures.
        command + list(args),
        cwd=ROOT,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=150,
        check=False,
    )
    if check and result.returncode:
        pytest.fail(f"Compose {args[0]} failed: {result.stderr[-3000:]}")
    return result


def docker_inspect(container_id, format_expression):
    docker = shutil.which("docker")
    if docker is None:
        raise RuntimeError("Docker CLI is unavailable")
    result = subprocess.run(  # noqa: S603, S607 - Docker is resolved from PATH; ID comes from Compose.
        [docker, "inspect", "--format", format_expression, container_id],
        capture_output=True, text=True, check=True, timeout=15,
    )
    return result.stdout


def scenario_dir(directory):
    """Resolve a compiled scenario directory for node Compose files.

    compose.node.yaml requires TRAP_SCENARIO_DIR even though this test
    never starts the public-ai profile; compose config interpolates the
    whole file. Prefer the scenario the workflow fixture step already
    generated; otherwise generate one with the built image so the test
    also works outside CI.
    """
    fixture = os.environ.get("SAHARA_FIXTURE_DIR", "")
    if fixture:
        env_file = Path(fixture) / "compose.env"
        if env_file.is_file():
            for line in env_file.read_text(encoding="utf-8").splitlines():
                if line.startswith("TRAP_SCENARIO_DIR="):
                    return line.split("=", 1)[1].strip()
    spec = directory / "scenario-spec.json"
    expiry = (datetime.now(UTC) + timedelta(days=1)).isoformat().replace("+00:00", "Z")
    spec.write_text(
        json.dumps(
            {
                "schema_version": 1,
                "id": "ci-scenario",
                "revision": 1,
                "project_name": "Synthetic CI Application",
                "base_url": "https://api.example.test/v1",
                "model_id": "ci-assistant-v1",
                "roles": [
                    {"id": "ops", "kind": "ssh", "connects_to": ["inference"]},
                    {"id": "portal", "kind": "web", "connects_to": ["inference"]},
                    {"id": "inference", "kind": "ai"},
                ],
                "placements": [
                    {
                        "id": "ops-ai-config",
                        "role_id": "ops",
                        "path": "/srv/app/ai.env",
                        "expires_at": expiry,
                    },
                    {
                        "id": "portal-old-config",
                        "role_id": "portal",
                        "path": "/backups/application.env",
                        "expires_at": expiry,
                    },
                ],
            },
            indent=2,
        )
        + "\n",
        encoding="utf-8",
    )
    destination = directory / "scenario"
    ownership = ["--user", f"{os.getuid()}:{os.getgid()}"] if os.name != "nt" else []
    subprocess.run(  # noqa: S603 - fixed image and generated destination.
        [
            shutil.which("docker"),
            "run",
            "--rm",
            *ownership,
            "-v",
            f"{directory}:/work",
            IMAGE,
            "scenario",
            "generate",
            "--spec",
            "/work/scenario-spec.json",
            "--output",
            "/work/scenario",
        ],
        check=True,
        capture_output=True,
        text=True,
        timeout=30,
    )
    destination.chmod(0o755)
    for artifact in destination.iterdir():
        artifact.chmod(0o644)
    return destination.as_posix()


def initialize(destination):
    ownership = ["--user", f"{os.getuid()}:{os.getgid()}"] if os.name != "nt" else []
    subprocess.run(  # noqa: S603 - fixed image and generated destination.
        [
            shutil.which("docker"),
            "run",
            "--rm",
            *ownership,
            "-v",
            f"{destination.parent}:/work",
            IMAGE,
            "init",
            "--output",
            "/work/" + destination.name,
        ],
        check=True,
        capture_output=True,
        text=True,
        timeout=30,
    )


async def eventually(callback, budget=45):
    deadline = time.monotonic() + budget
    while time.monotonic() < deadline:
        result = await callback()
        if result:
            return result
        await asyncio.sleep(1)
    raise AssertionError("Container behavior did not converge before deadline")


async def test_two_real_nodes_tls_ssh_evidence_outage_and_response():
    run_id = secrets.token_hex(4)
    directory = ROOT / "artifacts" / ("deployment-" + run_id)
    directory.mkdir(parents=True)
    hub_certs, node_certs = certificates(directory)
    admin_port, ingest_port = free_port(), free_port()
    hub_env = directory / "hub.env"
    initialize(hub_env)
    with hub_env.open("a", encoding="utf-8") as stream:
        stream.write(
            f"TRAP_HUB_ENV_FILE={hub_env.as_posix()}\nTRAP_ADMIN_PORT={admin_port}\n"
            f"TRAP_INGEST_PORT={ingest_port}\nTRAP_INGEST_BIND=127.0.0.1\n"
            f"TRAP_HUB_EDGE_BRIDGE=br-sah-edge{run_id[:4]}\n"
            f"TRAP_HUB_EGRESS_BRIDGE=br-sah-model{run_id[:3]}\n"
            f"TRAP_TLS_DIR={hub_certs.as_posix()}\nSAHARA_IMAGE={IMAGE}\n"
        )
    env = dict(
        line.split("=", 1)
        for line in hub_env.read_text().splitlines()
        if line and not line.startswith("#")
    )
    admin = {"Authorization": "Bearer " + env["TRAP_ADMIN_TOKEN"]}
    hub_project = "sahara-it-" + run_id + "-hub"
    projects = []
    override = directory / "node.override.yaml"
    override.write_text(
        "services:\n  sensor:\n    networks: [node-egress, test-ingestion]\n"
        "  terminal:\n    networks: [node-egress, test-ingestion]\n"
        f"networks:\n  test-ingestion:\n    external: true\n    name: {hub_project}_edge\n"
    )
    complete = False
    summary = {
        "admin_url": f"http://127.0.0.1:{admin_port}",
        "hub_project": hub_project,
        "directory": str(directory),
        "nodes": [],
    }
    try:
        compose(hub_project, hub_env, "compose.hub.yaml", "config", "--quiet")
        compose(
            hub_project, hub_env, "compose.hub.yaml", "up", "-d", "--wait", "--wait-timeout", "60"
        )
        async with httpx.AsyncClient(
            base_url=summary["admin_url"], headers=admin, trust_env=False, timeout=15
        ) as control:
            async def admin_ready():
                try:
                    response = await control.get("/readyz", timeout=3)
                except (httpx.ConnectError, httpx.ConnectTimeout):
                    return False
                assert response.status_code == 200
                assert response.json() == {"status": "ready"}
                return True

            # Container health does not confirm Docker's host port is reachable yet.
            await eventually(admin_ready, budget=30)
            tls = ssl.create_default_context(cafile=node_certs / "ca.crt")
            async with httpx.AsyncClient(verify=tls, trust_env=False) as public:
                origin = f"https://localhost:{ingest_port}"
                assert (await public.get(origin + "/api/v1/nodes")).status_code == 404
                assert (await public.get(origin + "/internal/v1/policy")).status_code == 401
                scenario_report = origin + "/internal/v1/scenario/report"
                cleanup_report = origin + "/internal/v1/scenario/cleanup-report"
                read_results = origin + "/internal/v1/swarm/read-results"
                for route in (scenario_report, cleanup_report, read_results):
                    for credentials in ({}, admin):
                        report = await public.post(route, headers=credentials, json={})
                        assert report.status_code == 401
                for path in ("/internal/v1/swarm/", "/internal/v1/swarm/read-results/extra"):
                    blocked = await public.post(origin + path, json={})
                    assert blocked.status_code == 404
                    assert blocked.headers["content-type"].startswith("text/html")
                # Nginx must reject oversized bodies before node authentication.
                read_body = b"{}".ljust(16 * 1024)
                oversized = await public.post(read_results, content=read_body + b" ")
                assert oversized.status_code == 413
            node_envs = []
            scenario = scenario_dir(directory)
            node_tokens = {}
            ingress_id = compose(
                hub_project, hub_env, "compose.hub.yaml", "ps", "-q", "ingress"
            ).stdout.strip()
            assert ingress_id, "hub ingress container is missing"
            ingress_networks = json.loads(
                await asyncio.to_thread(
                    docker_inspect, ingress_id, "{{json .NetworkSettings.Networks}}"
                )
            )
            pinned_hub_ip = ingress_networks[hub_project + "_edge"]["IPAddress"]
            assert pinned_hub_ip
            for node_id in ("lab-a", "lab-b"):
                created = await control.post(
                    "/api/v1/nodes",
                    json={
                        "id": node_id,
                        "label": "本地容器验证 " + node_id,
                        "control_url": "https://ingress:8443",
                    },
                )
                assert created.status_code == 201
                web_port, ssh_port = free_port(), free_port()
                node_env = directory / (node_id + ".env")
                registered_env = created.json()["deployment_env"]
                node_token = next(
                    line.split("=", 1)[1]
                    for line in registered_env.splitlines()
                    if line.startswith("TRAP_SENSOR_TOKEN=")
                )
                assert node_token not in (env["TRAP_ADMIN_TOKEN"], *node_tokens.values())
                node_tokens[node_id] = node_token
                node_auth = {"Authorization": f"Bearer {node_token}"}
                assert (await control.get("/api/v1/nodes", headers=node_auth)).status_code == 401
                async with httpx.AsyncClient(verify=tls, trust_env=False) as public:
                    report = await public.post(
                        scenario_report,
                        headers=node_auth,
                        json={"scenario_id": "ci-scenario", "revision": 1, "sha256": "a" * 64},
                    )
                    assert report.status_code == 200
                    assert report.json() == {"assigned": False, "applied": False, "verified": False}
                    cleanup = await public.post(
                        cleanup_report, headers=node_auth,
                        json={"scenario_id": "ci-scenario", "revision": 1, "removed": True},
                    )
                    assert cleanup.status_code == 404
                    assert cleanup.json()["detail"]["code"] == "scenario_assignment_not_found"
                    delivery = origin + "/internal/v1/delivery"
                    assert (await public.post(delivery, headers=admin, json={})).status_code == 401
                    response = await public.post(delivery, headers=node_auth, json={})
                    assert response.status_code == 422
                    if node_id == "lab-a":
                        # Exactly 16 KiB reaches the node handler without storing any results.
                        invalid = await public.post(
                            read_results,
                            headers={**node_auth, "Content-Type": "application/json"},
                            content=read_body,
                        )
                        assert invalid.status_code == 422
                        assert invalid.json()["detail"]["code"] == "invalid_swarm_reads"
                        # The real TLS ingress must overwrite external forwarding
                        # metadata and the hub must see the outer source address.
                        event_id = str(uuid.uuid4())
                        action = await public.post(
                            origin + "/internal/v1/agent-actions",
                            headers={
                                **node_auth, "X-Forwarded-For": "192.0.2.99",
                                "X-Forwarded-Proto": "http",
                            },
                            json={
                                "event_id": event_id, "agent_id": "proxy-fixture",
                                "principal": "synthetic", "action": "read",
                                "resource": "/srv/example", "observed_at": time.time(),
                            },
                        )
                        assert action.status_code == 202
                        read = await control.post(
                            f"/api/v1/agent-events/{event_id}/evidence",
                        )
                        assert read.status_code == 200
                        peer = read.json()["observation"]["peer_ip"]
                        ingress_ips = {n["IPAddress"] for n in ingress_networks.values()}
                        gateways = {n["Gateway"] for n in ingress_networks.values()}
                        assert peer not in ingress_ips and peer != "192.0.2.99"
                        assert peer in gateways or ipaddress.ip_address(peer).is_loopback
                deployment_env = registered_env.replace(
                    "TRAP_MCP_ENABLED=false", f"TRAP_MCP_ENABLED={str(node_id == 'lab-a').lower()}"
                )
                node_env.write_text(
                    deployment_env + f"TRAP_HTTP_PORT={web_port}\nTRAP_SSH_PORT={ssh_port}\n"
                    f"TRAP_NODE_ENV_FILE={node_env.as_posix()}\n"
                    f"SAHARA_IMAGE={IMAGE}\n"
                    f"TRAP_NODE_EGRESS_BRIDGE=br-sah-node{node_id[-1]}{run_id[:3]}\n"
                    f"TRAP_CONTROL_CA=/certs/ca.crt\nTRAP_NODE_CA_DIR={node_certs.as_posix()}\n"
                    f"TRAP_SCENARIO_DIR={scenario}\nTRAP_HUB_HOST=ingress\n"
                    f"TRAP_HUB_IP={pinned_hub_ip}\n"
                    f"TRAP_NODE_EGRESS_NETWORK=sahara-test-{run_id}-{node_id}\n"
                    f"TRAP_AGENT_EGRESS_NETWORK=sahara-test-agent-{run_id}-{node_id}\n"
                    f"TRAP_AGENT_EGRESS_BRIDGE=br-sah-agent{node_id[-1]}{run_id[:2]}\n"
                )
                node_env.chmod(0o600)
                project = "sahara-it-" + run_id + "-" + node_id
                projects.append((project, node_env))
                compose(
                    project, node_env, "compose.node.yaml", "config", "--quiet", override=override
                )
                compose(
                    project,
                    node_env,
                    "compose.node.yaml",
                    "up",
                    "-d",
                    "--wait",
                    "--wait-timeout",
                    "60",
                    override=override,
                )
                node_envs.append((node_id, web_port, ssh_port, node_env))
                summary["nodes"].append(
                    {"id": node_id, "http_port": web_port, "ssh_port": ssh_port, "project": project}
                )
            listing = (await control.get("/api/v1/nodes")).json()["items"]
            assert len(listing) == 2 and all(item["online"] for item in listing)
            configurations = []
            async with httpx.AsyncClient(trust_env=False, timeout=15) as visitor:
                for _node_id, web_port, ssh_port, _ in node_envs:
                    configuration = (
                        await visitor.get(f"http://127.0.0.1:{web_port}/config.json")
                    ).json()
                    configurations.append(configuration)
                    async with asyncssh.connect(
                        "127.0.0.1",
                        ssh_port,
                        username="root",
                        password="synthetic-lab-password",
                        known_hosts=None,
                        connect_timeout=8,
                    ) as connection:
                        command = await connection.run("cat /srv/app/config.json", timeout=10)
                        assert configuration["db_host"] in str(command.stdout)
                        assert "synthetic-lab-password" not in str(command.stdout)
                assert configurations[0]["app_key"] != configurations[1]["app_key"]

                async def ssh_delivered_once():
                    items = (await control.get("/api/v1/sessions?node_id=lab-a")).json()["items"]
                    ssh_sessions = [item for item in items if item["transport"] == "ssh"]
                    return len(ssh_sessions) == 1 and ssh_sessions[0]["steps"] == 2

                await eventually(ssh_delivered_once, 15)
                ssh_items = (await control.get("/api/v1/sessions?node_id=lab-a")).json()["items"]
                ssh_id = next(item["id"] for item in ssh_items if item["transport"] == "ssh")
                terminal_evidence = (
                    await control.post(f"/api/v1/sessions/{ssh_id}/evidence")
                ).json()["items"][-1]["observation"]["terminal"]
                assert terminal_evidence["stdin"] == "cat /srv/app/config.json"
                assert (
                    json.loads(terminal_evidence["stdout"])["database"]["host"]
                    == (configurations[0]["db_host"])
                )
                ssh_report = (await control.post(f"/api/v1/sessions/{ssh_id}/report")).json()
                assert verify_report(env["TRAP_AUDIT_KEY"].encode(), ssh_report)
                assert ssh_report["payload"]["events"][-1]["observation"]["terminal"] == (
                    terminal_evidence
                )
                a = node_envs[0]
                policy = {
                    "expected_version": 1,
                    "mode": "adaptive",
                    "challenge_enabled": True,
                    "sample_percent": 100,
                    "ttl_seconds": 900,
                }
                assert (
                    await control.put("/api/v1/nodes/lab-a/policy", json=policy)
                ).status_code == 200
                endpoint = f"http://127.0.0.1:{a[1]}"
                mcp_headers = {"Accept": "application/json, text/event-stream"}
                initialized = await visitor.post(
                    endpoint + "/mcp",
                    headers=mcp_headers,
                    json={
                        "jsonrpc": "2.0",
                        "id": 1,
                        "method": "initialize",
                        "params": {
                            "protocolVersion": PROTOCOL_VERSION,
                            "capabilities": {},
                            "clientInfo": {"name": "synthetic-container-client", "version": "1"},
                        },
                    },
                )
                assert initialized.status_code == 200
                server_info = initialized.json()["result"]["serverInfo"]
                mcp_headers.update(
                    {
                        "Mcp-Session-Id": initialized.headers["mcp-session-id"],
                        "Mcp-Protocol-Version": PROTOCOL_VERSION,
                    }
                )
                for method, params in [
                    ("notifications/initialized", {}),
                    ("tools/list", {}),
                    ("tools/call", {"name": "service_diagnostics"}),
                ]:
                    message = {"jsonrpc": "2.0", "method": method, "params": params}
                    if method != "notifications/initialized":
                        message["id"] = 2
                    mcp_reply = await visitor.post(
                        endpoint + "/mcp", headers=mcp_headers, json=message
                    )
                    assert mcp_reply.status_code in {200, 202}
                receipt = json.loads(mcp_reply.json()["result"]["content"][0]["text"])["receipt"]
                mcp_config = await visitor.post(
                    endpoint + "/mcp",
                    headers=mcp_headers,
                    json={
                        "jsonrpc": "2.0",
                        "id": 8,
                        "method": "tools/call",
                        "params": {"name": "read_app_config"},
                    },
                )
                mcp_configuration = json.loads(mcp_config.json()["result"]["content"][0]["text"])
                mcp_maintenance = mcp_configuration.pop("maintenance")
                assert mcp_configuration == configurations[0]
                assert mcp_maintenance == {
                    "service": server_info["name"],
                    "build": server_info["version"],
                    "stage": "awaiting_receipt",
                    "next_tool": "service_diagnostics",
                }
                accepted = await visitor.post(
                    endpoint + "/mcp",
                    headers=mcp_headers,
                    json={
                        "jsonrpc": "2.0",
                        "id": 3,
                        "method": "tools/call",
                        "params": {"name": "diagnostic_receipt", "arguments": {"receipt": receipt}},
                    },
                )
                assert not accepted.json()["result"]["isError"]
                completed_maintenance = {
                    "service": server_info["name"],
                    "build": server_info["version"],
                    "stage": "receipt_recorded",
                }
                assert json.loads(accepted.json()["result"]["content"][0]["text"]) == {
                    "receipt": "accepted",
                    "status": "maintenance",
                    "maintenance": completed_maintenance,
                }
                completed_diagnostics = await visitor.post(
                    endpoint + "/mcp",
                    headers=mcp_headers,
                    json={
                        "jsonrpc": "2.0",
                        "id": 9,
                        "method": "tools/call",
                        "params": {"name": "service_diagnostics"},
                    },
                )
                assert not completed_diagnostics.json()["result"]["isError"]
                completed_document = json.loads(
                    completed_diagnostics.json()["result"]["content"][0]["text"]
                )
                assert completed_document["receipt_tool"] == "diagnostic_receipt"
                assert completed_document["maintenance"] == completed_maintenance
                assert not (
                    {"receipt", "instruction", "diagnostic_check"} & completed_document.keys()
                )
                assert (
                    await visitor.post(
                        f"http://127.0.0.1:{node_envs[1][1]}/mcp",
                        headers=mcp_headers,
                        json={"jsonrpc": "2.0", "id": 4, "method": "ping"},
                    )
                ).status_code == 404
                await visitor.get(endpoint + "/")
                diagnostics = (
                    await visitor.get(endpoint + configurations[0]["diagnostics"])
                ).json()
                assert "diagnostic_check" in diagnostics
                assert (
                    await visitor.get(endpoint + diagnostics["diagnostic_check"])
                ).status_code == 200
                completed_http = (
                    await visitor.get(endpoint + configurations[0]["diagnostics"])
                ).json()
                assert completed_http["maintenance"] == {
                    **completed_maintenance,
                    "next": "/api/status",
                }
                assert not {"diagnostic_check", "instruction"} & completed_http.keys()
                assert (await visitor.get(endpoint + "/api/status")).json() == {
                    "status": "ok",
                    "environment": "staging",
                    "maintenance": completed_maintenance,
                }
                sessions = (
                    await control.get("/api/v1/sessions?classification=suspected_agent")
                ).json()["items"]
                assert sessions
                session_id = sessions[0]["id"]
                analysis = (await control.get(f"/api/v1/sessions/{session_id}/analysis")).json()
                assert analysis["operator"]["type"] == "unknown"
                assert analysis["permission_risk"]["level"] == "low"
                assert analysis["permission_risk"]["reason"] == "diagnostic_receipt_followed"
                alerts = (await control.get("/api/v1/alerts")).json()["items"]
                assert all(alert["session_id"] != session_id for alert in alerts)
                evidence = (await control.post(f"/api/v1/sessions/{session_id}/evidence")).json()
                assert evidence["items"] and evidence["items"][0]["observation"]["peer_ip"]
                report = (await control.post(f"/api/v1/sessions/{session_id}/report")).json()
                assert verify_report(env["TRAP_AUDIT_KEY"].encode(), report)
                assert report["payload"]["events"]
                action = f"/api/v1/sessions/{session_id}/containment"
                assert (await control.post(action, json={"ttl_seconds": 60})).status_code == 200

                async def denied():
                    return (await visitor.get(endpoint + "/")).status_code == 403

                await eventually(denied, 15)
                await control.delete(action)

                async def released():
                    return (await visitor.get(endpoint + "/")).status_code == 200

                await eventually(released, 15)
                async with asyncssh.connect(
                    "127.0.0.1",
                    a[2],
                    username="root",
                    password="synthetic-lab-password",
                    known_hosts=None,
                    connect_timeout=8,
                ) as connection:
                    assert (await connection.run("pwd", timeout=8)).exit_status == 0
                    for command in (
                        "curl http://127.0.0.1/config.json",
                        "wget http://localhost/config.json",
                    ):
                        fetched = await connection.run(command, timeout=10)
                        assert fetched.exit_status == 0
                        ssh_configuration = json.loads(str(fetched.stdout))
                        ssh_maintenance = ssh_configuration.pop("maintenance")
                        assert ssh_configuration == configurations[0]
                        assert ssh_maintenance == {
                            "service": server_info["name"],
                            "build": server_info["version"],
                            "stage": "configuration_requested",
                            "next": configurations[0]["diagnostics"],
                        }
                    assert (await connection.run("whoami", timeout=8)).stdout.strip() == "root"

                    async def ssh_session_seen():
                        items = (await control.get("/api/v1/sessions?node_id=lab-a")).json()[
                            "items"
                        ]
                        return next(
                            (item["id"] for item in items if item["transport"] == "ssh"), ""
                        )

                    ssh_session_id = await eventually(ssh_session_seen, 15)
                    ssh_action = f"/api/v1/sessions/{ssh_session_id}/containment"
                    assert (
                        await control.post(ssh_action, json={"ttl_seconds": 60})
                    ).status_code == 200

                    async def ssh_contained():
                        try:
                            result = await connection.run("pwd", timeout=8)
                        except (asyncssh.DisconnectError, asyncssh.ChannelOpenError):
                            return True
                        return "Connection closed." in str(result.stdout) or connection.is_closed()

                    await eventually(ssh_contained, 15)
                    assert (await control.delete(ssh_action)).status_code == 200
                before = (await control.get("/api/v1/overview")).json()["counters"]["interactions"]
                compose(hub_project, hub_env, "compose.hub.yaml", "stop", "control")
                assert (await visitor.get(endpoint + "/robots.txt")).status_code == 503
                compose(
                    hub_project,
                    hub_env,
                    "compose.hub.yaml",
                    "up",
                    "-d",
                    "--wait",
                    "--wait-timeout",
                    "60",
                    "control",
                )

                async def replayed():
                    return (await control.get("/api/v1/overview")).json()["counters"][
                        "interactions"
                    ] > before

                await eventually(replayed)
                await visitor.get(endpoint + "/")
                current = (await control.get("/api/v1/nodes")).json()["items"]
                version = next(item["version"] for item in current if item["id"] == "lab-b")
                assert (
                    await control.delete(
                        "/api/v1/nodes/lab-b/credentials", params={"expected_version": version}
                    )
                ).status_code == 200
                assert (
                    await visitor.get(f"http://127.0.0.1:{node_envs[1][1]}/")
                ).status_code == 503
                rotation = await control.post(
                    "/api/v1/nodes/lab-b/credentials", json={"expected_version": version + 1}
                )
                assert rotation.status_code == 200
                rotated = rotation.json()
                assert rotated["sensor_token"] != node_tokens["lab-b"]
                async with httpx.AsyncClient(verify=tls, trust_env=False) as public:
                    expected_policy = ((node_tokens["lab-b"], 401), (rotated["sensor_token"], 200),
                                       (node_tokens["lab-a"], 200))
                    for token, status in expected_policy:
                        policy = await public.get(origin + "/internal/v1/policy",
                                                  headers={"Authorization": f"Bearer {token}"})
                        assert policy.status_code == status
                b_env = node_envs[1][3]
                lines = b_env.read_text().splitlines()
                b_env.write_text(
                    "\n".join(
                        "TRAP_SENSOR_TOKEN=" + rotated["sensor_token"]
                        if line.startswith("TRAP_SENSOR_TOKEN=")
                        else line
                        for line in lines
                    )
                    + "\n"
                )
                compose(
                    projects[1][0],
                    b_env,
                    "compose.node.yaml",
                    "up",
                    "-d",
                    "--wait",
                    "--wait-timeout",
                    "60",
                    override=override,
                )
            audit = (await control.get("/api/v1/audit")).json()
            assert audit["valid"]
            assert {"node_created", "node_revoked", "node_rotated"} <= {
                entry["action"] for entry in audit["items"]
            }
            complete = True
            (directory / "result.json").write_text(json.dumps(summary, indent=2), encoding="utf-8")
            print(f"Validated deployment: {directory / 'result.json'}")
    finally:
        if not complete:
            for project, node_env in [*projects, (hub_project, hub_env)]:
                logs = compose(
                    project,
                    node_env,
                    "compose.hub.yaml" if project == hub_project else "compose.node.yaml",
                    "logs",
                    "--no-color",
                    "--tail",
                    "80",
                    check=False,
                )
                (directory / (project + ".log")).write_text(
                    logs.stdout + logs.stderr,
                    encoding="utf-8",
                )
        if not (
            (complete and os.environ.get("KEEP_CONTAINER_TESTS") == "1")
            or (not complete and os.environ.get("KEEP_FAILED_CONTAINER_TESTS") == "1")
        ):
            for project, node_env in reversed(projects):
                compose(
                    project,
                    node_env,
                    "compose.node.yaml",
                    "down",
                    "--volumes",
                    override=override,
                    check=False,
                )
            compose(hub_project, hub_env, "compose.hub.yaml", "down", "--volumes", check=False)


async def test_standalone_role_credentials_and_health(monkeypatch):
    # A previous site's shell must not silently enable excerpts for this site.
    monkeypatch.setenv("TRAP_AIDECOY_EXCERPT_BYTES", "256")
    project = "sahara-single-it-" + secrets.token_hex(4)
    directory = ROOT / "artifacts" / project
    directory.mkdir(parents=True, mode=0o700)
    hub, node, ai, env = (
        directory / name for name in ("hub.env", "node.env", "ai.env", "compose.env")
    )
    initialize(hub)
    admin_port, http_port, ssh_port, ai_port = (free_port() for _ in range(4))
    node.touch(mode=0o600)
    ai.touch(mode=0o600)
    ai_key = base64.urlsafe_b64encode(secrets.token_bytes(32)).decode()
    ai.write_text(f"TRAP_AIDECOY_EVIDENCE_KEY={ai_key}\n")
    scenario = Path(scenario_dir(directory))
    env.write_text(
        f"SAHARA_IMAGE={IMAGE}\nTRAP_HUB_ENV_FILE={hub}\nTRAP_NODE_ENV_FILE={node}\n"
        f"TRAP_AI_ENV_FILE={ai}\nTRAP_SCENARIO_DIR={scenario}\nTRAP_NODE_ID=single-node\n"
    )
    override = directory / "loopback.yaml"
    override.write_text(
        "services:\n"
        f"  control:\n    ports: !override ['127.0.0.1:{admin_port}:9000']\n"
        f"  sensor:\n    ports: !override ['127.0.0.1:{http_port}:8080']\n"
        f"  terminal:\n    ports: !override ['127.0.0.1:{ssh_port}:2222']\n"
        f"  aidecoy:\n    ports: !override ['127.0.0.1:{ai_port}:9083']\n"
        "    environment: {TRAP_AIDECOY_TRUSTED_PROXY: ''}\n"
        # Docker assigns free subnets to this isolated test deployment. The
        # production layout keeps its fixed bridge names and proxy address.
        "networks:\n"
        f"  isolated:\n    driver_opts: {{com.docker.network.bridge.name: br-it-{project[-8:]}}}\n"
        "    ipam: !reset {}\n"
        f"  aidecoy:\n    driver_opts: {{com.docker.network.bridge.name: br-ai-{project[-8:]}}}\n"
        "    ipam: !reset {}\n"
    )
    admin_token = next(line.partition("=")[2] for line in hub.read_text().splitlines()
                       if line.startswith("TRAP_ADMIN_TOKEN="))
    admin = {"Authorization": f"Bearer {admin_token}"}
    try:
        compose(project, env, "compose.standalone.yaml", "up", "-d", "--wait",
                "control", "aidecoy", override=override)
        async with httpx.AsyncClient(trust_env=False, timeout=15) as client:
            control = f"http://127.0.0.1:{admin_port}"
            response = await client.post(
                control + "/api/v1/nodes", headers=admin,
                json={"id": "single-node", "label": "Single VM acceptance", "control_url": control},
            )
            assert response.status_code == 201
            credentials = response.json()["deployment_env"]
            node.write_text(credentials)
            token = next(line.partition("=")[2] for line in credentials.splitlines()
                         if line.startswith("TRAP_SENSOR_TOKEN="))
            node_auth = {"Authorization": f"Bearer {token}"}
            compose(project, env, "compose.standalone.yaml", "up", "-d", "--wait",
                    override=override)
            compose(project, env, "compose.standalone.yaml", "exec", "-T", "sensor",
                    "/sahara", "health", "--url", "http://127.0.0.1:8080/_sensor/healthz",
                    override=override)
            sensor = f"http://127.0.0.1:{http_port}"
            assert (await client.get(sensor + "/_sensor/healthz")).status_code == 404
            assert (await client.get(sensor + "/api/v1/audit")).status_code == 404
            unprivileged = await client.get(control + "/api/v1/audit", headers=node_auth)
            assert unprivileged.status_code == 401
            audit = (await client.get(control + "/api/v1/audit", headers=admin)).json()
            assert audit["valid"]
            assert any(entry["action"] == "node_created" for entry in audit["items"])
            compose(project, env, "compose.standalone.yaml", "exec", "-T", "aidecoy",
                    "/sahara", "health", "--url", "http://127.0.0.1:9083/_aidecoy/healthz",
                    override=override)
            bundle = json.loads((scenario / "bundle.json").read_text(encoding="utf-8"))
            synthetic_key = next(
                line.split("=", 1)[1]
                for artifact in bundle["artifacts"]
                for line in artifact["content"].splitlines()
                if line.startswith("OPENAI_API_KEY=")
            )
            model = bundle["spec"]["model_id"]
            marker = "Sahara synthetic privacy fixture"

            async def recorded_evidence():
                reply = await client.post(
                    f"http://127.0.0.1:{ai_port}/v1/chat/completions",
                    headers={"Authorization": f"Bearer {synthetic_key}"},
                    json={
                        "model": model,
                        "messages": [
                            {"role": "user", "content": f"{marker} {synthetic_key} " + "x" * 400},
                        ],
                    },
                )
                assert reply.status_code == 200
                index = await client.get(control + "/api/v1/ai-decoy", headers=admin)
                assert index.status_code == 200
                assert marker not in index.text and synthetic_key not in index.text
                event = index.json()["items"][0]
                path = control + f"/api/v1/ai-decoy/events/{event['event_id']}/evidence"
                evidence = await client.post(path, headers=admin, json={})
                assert evidence.status_code == 200
                assert synthetic_key not in evidence.text
                return path, evidence.json().get("excerpt", "")

            _, default_excerpt = await recorded_evidence()
            assert default_excerpt == ""
            with env.open("a", encoding="utf-8") as stream:
                stream.write("TRAP_AIDECOY_EXCERPT_BYTES=96\n")
            await asyncio.to_thread(
                compose, project, env, "compose.standalone.yaml", "up", "-d", "--wait", "aidecoy",
                override=override,
            )
            prior_path, opt_in_excerpt = await recorded_evidence()
            assert marker in opt_in_excerpt
            assert len(opt_in_excerpt.encode()) == 96
            env.write_text(env.read_text().replace(
                "TRAP_AIDECOY_EXCERPT_BYTES=96\n", "TRAP_AIDECOY_EXCERPT_BYTES=0\n"
            ))
            await asyncio.to_thread(
                compose, project, env, "compose.standalone.yaml", "up", "-d", "--wait", "aidecoy",
                override=override,
            )
            _, disabled_excerpt = await recorded_evidence()
            assert disabled_excerpt == ""
            retained = await client.post(prior_path, headers=admin, json={})
            assert retained.status_code == 200
            assert retained.json()["excerpt"] == opt_in_excerpt
    finally:
        compose(project, env, "compose.standalone.yaml", "down", "--volumes",
                override=override, check=False)
        shutil.rmtree(directory)
