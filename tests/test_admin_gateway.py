"""Exercise the public management boundary against a disposable real control server."""

import asyncio
import ipaddress
import json
import os
import re
import secrets
import shutil
import ssl
import subprocess
from collections import Counter
from urllib.parse import urlsplit

import httpx
import pytest
from playwright.async_api import async_playwright, expect
from test_deployment import (
    IMAGE,
    ROOT,
    certificates,
    compose,
    docker_inspect,
    eventually,
    free_port,
    initialize,
)

pytestmark = pytest.mark.skipif(
    os.environ.get("RUN_CONTAINER_TESTS") != "1",
    reason="Set RUN_CONTAINER_TESTS=1 with Docker running",
)
CADDY_IMAGE = (
    "caddy:2.11.9-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0"
)


@pytest.mark.parametrize(
    ("bind", "upstream"),
    [("127.0.0.1", "9083"), ("0.0.0.0", "9084")],  # noqa: S104 - parse only, no listener.
)
def test_caddy_uses_one_certificate_policy_for_both_listeners(bind, upstream):
    config = ROOT / "deploy" / "Caddyfile.admin"
    command = [
        shutil.which("docker"), "run", "--rm", "--network", "none",
        "-e", "TRAP_ADMIN_HOST=admin.example.test", "-e", f"TRAP_ADMIN_BIND={bind}",
        "-e", f"TRAP_PUBLIC_AI_UPSTREAM_PORT={upstream}",
        "-v", f"{config}:/etc/caddy/Caddyfile:ro", CADDY_IMAGE,
        "caddy", "adapt", "--config", "/etc/caddy/Caddyfile",
    ]
    result = subprocess.run(  # noqa: S603 - pinned image and repository config.
        command, text=True, capture_output=True, check=True, timeout=30,
    )
    apps = json.loads(result.stdout)["apps"]
    listens = {addr for server in apps["http"]["servers"].values() for addr in server["listen"]}
    assert listens == {f"{bind}:443", "0.0.0.0:8443", "127.0.0.1:9081"}
    policy, = apps["tls"]["automation"]["policies"]
    issuer, = policy["issuers"]
    assert issuer["module"] == "acme" and issuer["profile"] == "shortlived"
    assert f'"dial": "127.0.0.1:{upstream}"' in json.dumps(apps["http"])


async def test_https_admin_authentication_isolation_limits_and_private_logs():
    project = "sahara-admin-it-" + secrets.token_hex(4)
    directory = ROOT / "artifacts" / project
    directory.mkdir(parents=True, mode=0o700)
    hub_certs, node_certs = certificates(directory)
    hub_env = directory / "hub.env"
    initialize(hub_env)
    port = free_port()
    access_password = secrets.token_urlsafe(32)
    hashed = await asyncio.to_thread(
        subprocess.run,  # noqa: S603 - pinned image, synthetic password supplied through stdin.
        [
            shutil.which("docker"), "run", "--rm", "-i",
            CADDY_IMAGE,
            "caddy", "hash-password", "--algorithm", "bcrypt", "--bcrypt-cost", "10",
        ],
        input=access_password + "\n", text=True, capture_output=True, check=True, timeout=30,
    )
    access_env = directory / "access.env"
    access_env.write_text(
        "TRAP_ACCESS_USER=operator\n"
        + "TRAP_ACCESS_PASSWORD_HASH='" + hashed.stdout.strip() + "'\n"
        + f"TRAP_ACCESS_ORIGIN=https://127.0.0.1:{port}\n",
        encoding="utf-8",
    )
    with hub_env.open("a", encoding="utf-8") as stream:
        stream.write(
            f"TRAP_ADMIN_HOST=127.0.0.1\nTRAP_ACCESS_IMAGE={IMAGE}\n"
            + f"TRAP_ACCESS_ENV_FILE={access_env.as_posix()}\n"
        )
    env = dict(
        line.split("=", 1)
        for line in hub_env.read_text().splitlines()
        if line and not line.startswith("#")
    )
    configuration = (ROOT / "deploy" / "Caddyfile.admin").read_text(encoding="utf-8")
    configuration, issuers = re.subn(
        r"\tcert_issuer acme \{.*?\n\t\}\n", "", configuration, flags=re.S,
    )
    assert issuers == 1
    configuration, tls_blocks = re.subn(
        r"(https://\{\$TRAP_ADMIN_HOST\}(?::8443)? \{\n)",
        r"\1\ttls /certs/server.crt /certs/server.key\n", configuration,
    )
    assert tls_blocks == 2
    local_config = directory / "Caddyfile"
    local_config.write_text(
        configuration,
        encoding="utf-8",
    )
    local_config.chmod(0o644)
    override = directory / "compose.test.json"
    override.write_text(
        json.dumps(
            {
                "services": {
                    "control": {
                        "image": IMAGE,
                        "command": ["serve", "control", "--host", "127.0.0.1", "--port", "9000"],
                        "env_file": [hub_env.as_posix()],
                        "environment": {
                            "TRAP_STATE_DIR": "/data",
                            "TRAP_MANAGED_PROXY_CIDRS": "127.0.0.1",
                        },
                        "volumes": ["control-data:/data"],
                        "ports": [f"127.0.0.1:{port}:443"],
                        "healthcheck": {
                            "test": [
                                "CMD", "/sahara", "health", "--url",
                                "http://127.0.0.1:9000/readyz",
                            ],
                            "interval": "1s", "timeout": "3s", "retries": 20,
                        },
                    },
                    "gateway": {
                        "network_mode": "service:control",
                        "depends_on": {"control": {"condition": "service_healthy"}},
                    },
                    "access": {
                        "network_mode": "service:control",
                        "depends_on": {"control": {"condition": "service_healthy"}},
                    },
                    "https": {
                        "network_mode": "service:control",
                        "volumes": [
                            f"{local_config.as_posix()}:/etc/caddy/Caddyfile:ro",
                            f"{hub_certs.as_posix()}:/certs:ro",
                        ],
                    },
                },
                "volumes": {"control-data": {}},
            }
        ),
        encoding="utf-8",
    )
    try:
        # Docker forwards the host loopback port to control's bridge IP, not
        # its loopback. Bind only that private address in the shared namespace.
        compose(
            project, hub_env, "compose.admin.yaml", "up", "-d", "--wait",
            "--wait-timeout", "90", "control", override=override,
        )
        published = compose(
            project, hub_env, "compose.admin.yaml", "port", "control", "443", override=override,
        ).stdout.strip()
        assert published == f"127.0.0.1:{port}"
        control_id = compose(
            project, hub_env, "compose.admin.yaml", "ps", "-q", "control", override=override,
        ).stdout.strip()
        assert control_id, "admin test control container is missing"
        networks = json.loads(
            await asyncio.to_thread(
                docker_inspect, control_id, "{{json .NetworkSettings.Networks}}"
            )
        )
        assert set(networks) == {f"{project}_default"}
        address = ipaddress.IPv4Address(networks[f"{project}_default"]["IPAddress"])
        private_ranges = ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")
        assert any(address in ipaddress.ip_network(cidr) for cidr in private_ranges)
        fixture = json.loads(override.read_text(encoding="utf-8"))
        fixture["services"]["https"]["environment"] = {"TRAP_ADMIN_BIND": str(address)}
        override.write_text(json.dumps(fixture), encoding="utf-8")
        compose(
            project, hub_env, "compose.admin.yaml", "up", "-d", "--wait",
            "--wait-timeout", "90", override=override,
        )
        context = ssl.create_default_context(cafile=str(node_certs / "ca.crt"))
        marker = "synthetic-privacy-check-" + secrets.token_hex(8)
        async with httpx.AsyncClient(
            base_url=f"https://127.0.0.1:{port}", verify=context, trust_env=False, timeout=10,
        ) as client:
            home = await client.get("/")
            assert home.status_code == 303 and home.headers["location"] == "/_access/login"
            assert "Sahara" not in home.text
            assert home.headers["cache-control"] == "no-store"
            assert home.headers["x-frame-options"] == "DENY"
            assert "server" not in home.headers
            assert (await client.get("/assets/app.js")).status_code == 401
            assert (await client.get("/assets/workflow-timeline.js")).status_code == 401
            headers = {"Authorization": "Bearer " + env["TRAP_ADMIN_TOKEN"]}
            assert (await client.get("/api/v1/overview", headers=headers)).status_code == 401
            login = await client.get("/_access/login")
            assert login.status_code == 200 and 'id="access-login"' in login.text
            assert "Sahara" not in login.text
            csrf = client.cookies.get("__Host-sahara_csrf")
            fields = {"username": "operator", "password": access_password, "csrf": csrf}
            assert (await client.post("/_access/login", data=fields)).status_code == 403
            failed = await client.post(
                "/_access/login", data={**fields, "password": "synthetic-invalid"},
                headers={"Origin": str(client.base_url).rstrip("/")},
            )
            assert failed.status_code == 401
            fields["csrf"] = client.cookies.get("__Host-sahara_csrf")
            logged_in = await client.post(
                "/_access/login", data=fields,
                headers={"Origin": str(client.base_url).rstrip("/")},
            )
            assert logged_in.status_code == 303
            session_header = logged_in.headers.get_list("set-cookie")[0]
            assert all(item in session_header for item in ("Secure", "HttpOnly", "SameSite=Strict"))
            home = await client.get("/")
            assert home.status_code == 200 and 'id="login-form"' in home.text
            assert (await client.get("/assets/app.js")).status_code == 200
            for path in ("/api/v1/overview", "/api/v1/nodes", "/metrics"):
                assert (await client.get(path)).status_code == 401
            bad = await client.get(
                "/api/v1/overview?token=" + marker,
                headers={"Authorization": "Bearer " + marker},
            )
            assert bad.status_code == 401
            assert (await client.get("/api/v1/overview", headers=headers)).status_code == 200
            assert (await client.get("/api/v1/nodes", headers=headers)).status_code == 200
            assert (await client.get("/metrics", headers=headers)).status_code == 200
            for path in (
                "/internal/v1/heartbeat", "/internal/v1/interact", "/healthz", "/readyz",
                "/_admin/healthz", "/_access/healthz", "/config/",
                "/api/v1/%2e%2e/%2e%2e/internal/v1/policy",
            ):
                assert (await client.get(path, headers=headers)).status_code == 404
            oversized = await client.post("/api/v1/nodes", content=b"x" * (1024 * 1024 + 1))
            assert oversized.status_code == 413
            responses = await asyncio.gather(
                *(
                    client.get(
                        "/api/v1/overview",
                        headers={"X-Forwarded-For": f"198.51.100.{number}"},
                    )
                    for number in range(1, 81)
                )
            )
            counts = Counter(response.status_code for response in responses)
            assert counts[429] > 0 and set(counts) <= {401, 429}
            assert (await client.get("/assets/workflow-timeline.js")).status_code == 200

            async def recovered():
                response = await client.get("/api/v1/overview", headers=headers)
                return response.status_code == 200

            await eventually(recovered, budget=15)
            await client.get("/_access/logout")
            previous_cookie = client.cookies.get("__Host-sahara_access")
            logged_out = await client.post(
                "/_access/logout", data={"csrf": client.cookies.get("__Host-sahara_csrf")},
                headers={"Origin": str(client.base_url).rstrip("/")},
            )
            assert logged_out.status_code == 303
            assert (await client.get(logged_out.headers["location"])).status_code == 200

            async def replay_rejected():
                replayed = await client.get(
                    "/api/v1/overview",
                    headers={**headers, "Cookie": "__Host-sahara_access=" + previous_cookie},
                )
                return replayed.status_code == 401

            await eventually(replay_rejected, budget=15)
        async with async_playwright() as playwright:
            browser = await playwright.chromium.launch()
            try:
                # Only this disposable test uses a private CA; httpx verified it above.
                page = await browser.new_page(ignore_https_errors=True)
                asset_statuses = {}

                def record_asset(response):
                    path = urlsplit(response.url).path
                    if path.startswith("/assets/"):
                        asset_statuses.setdefault(path, []).append(response.status)

                page.on("response", record_asset)
                await page.goto(f"https://127.0.0.1:{port}/")
                await expect(page.locator("#access-login")).to_be_visible()
                await page.locator("#username").fill("operator")
                await page.locator("#password").fill(access_password)
                await page.locator("#access-login button").click()
                await expect(page.locator("#login-form")).to_be_visible()
                await page.wait_for_load_state("load")
                required_assets = await page.locator(
                    'script[src^="/assets/"], link[rel="stylesheet"][href^="/assets/"]'
                ).evaluate_all(
                    "(items) => items.map(item => "
                    "item.getAttribute('src') || item.getAttribute('href'))"
                )
                assert required_assets
                failed_assets = {
                    path: asset_statuses.get(path, [])
                    for path in required_assets
                    if not asset_statuses.get(path)
                    or any(status not in (200, 304) for status in asset_statuses[path])
                }
                assert not failed_assets, (
                    f"Required management assets were unavailable: {failed_assets}"
                )
                await page.locator("#token").fill(env["TRAP_ADMIN_TOKEN"])
                async with page.expect_response(
                    lambda response: response.url.endswith("/api/v1/overview")
                    and response.status == 200
                ):
                    await page.locator("#login-form button").click()
                await expect(page.locator("#workspace")).to_be_visible()
                await page.locator("#logout").click()
                await expect(page.locator("#login-form")).to_be_visible()
                await page.goto(f"https://127.0.0.1:{port}/_access/logout")
                await page.get_by_role("button", name="退出外层登录").click()
                await expect(page.locator("#access-login")).to_be_visible()
                root_navigation_counts = Counter()

                async def root_redirects_to_login():
                    response = await page.goto(
                        f"https://127.0.0.1:{port}/",
                        wait_until="domcontentloaded", timeout=10000,
                    )
                    assert response is not None
                    root_navigation_counts[response.status] += 1
                    if response.status == 429:
                        return False
                    assert response.status == 200
                    assert response.url == f"https://127.0.0.1:{port}/_access/login"
                    redirected = response.request.redirected_from
                    assert redirected is not None
                    assert redirected.url == f"https://127.0.0.1:{port}/"
                    return True

                # The earlier burst can still occupy the management quota after logout.
                await eventually(root_redirects_to_login, budget=15)
                await expect(page.locator("#access-login")).to_be_visible()
            finally:
                await browser.close()
        logs = compose(
            project, hub_env, "compose.admin.yaml", "logs", "--no-color",
            "gateway", "https", "access",
            override=override,
        )
        assert marker not in logs.stdout
        assert env["TRAP_ADMIN_TOKEN"] not in logs.stdout
        assert access_password not in logs.stdout and previous_cookie not in logs.stdout
        assert "198.51.100." not in logs.stdout
        assert '"rate_limit":"REJECTED"' in logs.stdout
        print(
            f"HTTPS management verified; burst response counts: {dict(counts)}; "
            f"post-logout root navigation response counts: {dict(root_navigation_counts)}"
        )
    finally:
        compose(
            project, hub_env, "compose.admin.yaml", "down", "--volumes",
            override=override, check=False,
        )
