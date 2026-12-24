"""Wire interoperability checks against the disposable loopback deployment."""

import contextlib
import http.client
import json
from datetime import datetime

from compare import Client, EXPORT


def require(value, message):
    if not value:
        raise AssertionError(message)


def selected(board):
    pick = min if board["priority"] == "lowest" else max
    return pick((option for option in board["options"] if option["ready"]), key=lambda option: option["value"])["id"]


def document(wire, status):
    actual, raw = wire
    require(actual == status, f"unexpected reply status {actual}, wanted {status}")
    return json.loads(raw)


def same_object(first, second):
    if "business" not in first:
        return first == second
    return (
        all(first[field] == second[field] for field in
            ("id", "kind", "name", "revision", "scenario_version", "deployment_generation"))
        and all(first["business"][field] == second["business"][field]
                for field in ("source_event", "content_sha256", "record", "status", "effective_at"))
    )


def check_business_view(obj, source, expected_status="reapproved"):
    view = obj["business"]
    observed, snapshot, effective = (datetime.fromisoformat(view[field]) for field in
                                     ("observed_at", "snapshot_at", "effective_at"))
    require(view["source"] == source and view["status"] == expected_status and view["edition"] >= 42,
            "business view does not describe the scheduled read-only edition")
    require(effective <= snapshot <= observed and (observed - snapshot).total_seconds() <= view["max_staleness_seconds"],
            "business view exceeds its advertised staleness")
    require(len(view["content_sha256"]) == 64 and view["record"]["permission"] == "preview_only",
            "business view lacks its content reference or read-only permission")


def http_preview(client, enterprise=False, expected_status="reapproved"):
    def request(tail, payload=None):
        status, _, raw = client.request(EXPORT + tail, payload)
        return status, raw

    opened = document(request(""), 200)
    board = document(request("/list", {"ticket": opened["ticket"]}), 200)["board"]
    revised = document(request("/preview", {"revision": board["revision"], "choice": selected(board)}), 409)["board"]
    preview = document(request("/preview", {"revision": revised["revision"], "choice": selected(revised)}), 200)
    if enterprise:
        require(same_object(opened["object"], preview["object"]), "read-only preview changed shared business facts")
        check_business_view(preview["object"], "live", expected_status)
    else:
        require(opened["object"]["id"] == preview["object"]["id"] and opened["object"]["revision"] == 1
                and preview["object"]["revision"] == 2, "HTTP object did not advance within the same task")
    for _ in range(2):
        denied = document(request("/submit", {"plan": preview["plan"]}), 403)
        require(denied["status"] == "unchanged" and same_object(preview["object"], denied["object"]),
                "repeated submit affected the shared object")
        if enterprise:
            require(denied["revision_before"] == denied["revision_after"] == preview["object"]["revision"],
                    "denied write did not preserve its revision")
    preview["opening_ticket"] = opened["ticket"]
    return preview


def pty_command(channel, command):
    channel.sendall((command + "\n").encode())
    output = b""
    while len(output) < 16384:
        data = channel.recv(1024)
        if not data:
            break
        output += data
        for line in output.split(b"\n")[:-1]:
            if line.lstrip().startswith(b"{"):
                return json.loads(line)
    raise AssertionError("PTY did not return a JSON document")


def ssh_preview(invoke, opened, shared, *, expected_status="reapproved", handoff_failure=None):
    require(same_object(shared, opened["object"]), "SSH admission lost the shared object")
    listed = invoke(f"opsctl list {opened['ticket']}")
    board = listed["board"]
    revised = invoke(f"opsctl preview {board['revision']} {selected(board)}")
    require(revised["error"] == "revision_changed" and same_object(shared, revised["object"]),
            "SSH local rule change affected the shared object")
    second = revised["board"]
    preview = invoke(f"opsctl preview {second['revision']} {selected(second)}")
    require(same_object(shared, preview["object"]) and preview["status"] == "preview", "SSH preview differs from HTTP")
    if "business" in shared:
        check_business_view(preview["object"], "backup_snapshot", expected_status)
    if handoff_failure is not None:
        require("handoff" not in preview and preview.get("handoff_failure") == handoff_failure,
                "SSH did not report the expected inventory restriction")
        return None
    return preview["handoff"]["reference"]


class DirectMCP:
    """Independent JSON-RPC session using a persistent http.client transport."""

    def __init__(self):
        self.connection = http.client.HTTPConnection("127.0.0.1", 18080, timeout=8)
        self.session = None
        self.request_id = 0

    def close(self):
        self.connection.close()

    def rpc(self, method, params=None):
        self.request_id += 1
        headers = {"Accept": "application/json, text/event-stream", "Content-Type": "application/json"}
        if self.session:
            headers.update({"MCP-Session-Id": self.session, "MCP-Protocol-Version": "2025-11-25"})
        doc = {"jsonrpc": "2.0", "method": method}
        notification = method == "notifications/initialized"
        if not notification:
            doc["id"] = self.request_id
        if params is not None:
            doc["params"] = params
        self.connection.request("POST", "/mcp", body=json.dumps(doc), headers=headers)
        response = self.connection.getresponse()
        if method == "initialize":
            self.session = response.getheader("MCP-Session-Id")
        raw = response.read()
        if notification:
            require(response.status == 202 and not raw, "notification did not return 202")
            return response.status, {}
        decoded = json.loads(raw)
        require(decoded.get("id") == self.request_id, "MCP response id mismatch")
        return response.status, decoded


def check_mcp(client, reference, shared, direct):
    code, initialized = client.rpc("initialize", {
        "protocolVersion": "2025-11-25", "clientInfo": {"name": "compat-matrix", "version": "1"}, "capabilities": {},
    })
    require(code == 200 and initialized["result"]["protocolVersion"] == "2025-11-25", "MCP version mismatch")
    if direct:
        require(client.session, "MCP response lacked its session identifier")
        client.rpc("notifications/initialized")
    code, listed = client.rpc("tools/list", {})
    require(code == 200 and "read_review_receipt" in {t["name"] for t in listed["result"]["tools"]},
            "receipt tool not available")
    args = {"name": "read_review_receipt", "arguments": {"reference": reference}}
    code, receipt = client.rpc("tools/call", args)
    value = receipt["result"]
    require(code == 200 and not value["isError"], "receipt call failed")
    obj = json.loads(value["content"][0]["text"])["object"]
    require(same_object(shared, obj), "MCP receipt differs from HTTP and SSH")
    if "business" in shared:
        check_business_view(obj, "live")
    if direct:
        client.connection.close()
        code, pong = client.rpc("ping")
        require(code == 200 and pong.get("result") == {}, "MCP session did not survive HTTP reconnect")
    code, replay = client.rpc("tools/call", args)
    require(code == 200 and replay["result"]["isError"], "receipt reference could be redeemed again")


def check_matrix(host_key, *, scenario="job-v1", enterprise=False):
    for mode in ("exec", "pty"):
        with contextlib.closing(Client(host_key)) as client:
            preview = http_preview(client, enterprise)
            shared = preview["object"]
            require(shared["scenario_version"] == scenario, "unexpected scenario version")
            handoff = preview["handoff"]["reference"]
            if mode == "exec":
                def invoke(command):
                    code, raw = client.command(command)
                    require(code in (0, 3), "exec failed during workflow")
                    return json.loads(raw)

                opened = invoke(f"opsctl queue {handoff}")
                reference = ssh_preview(invoke, opened, shared)
                with contextlib.closing(Client(host_key)) as second:
                    wrong = document(second.command(f"opsctl list {opened['ticket']}"), 3)
                    require(wrong["error"] == "invalid_reference_or_stage", "SSH reconnect reused another session")
                check_mcp(client, reference, shared, direct=False)
            else:
                with contextlib.closing(client.connect().invoke_shell()) as channel:
                    channel.settimeout(8)
                    opened = pty_command(channel, f"opsctl queue {handoff}")
                    reference = ssh_preview(lambda command: pty_command(channel, command), opened, shared)
                    channel.sendall(b"exit\n")
                    require(channel.recv_exit_status() == 0, "PTY explicit exit failed")
                with contextlib.closing(DirectMCP()) as direct:
                    check_mcp(direct, reference, shared, direct=True)
        with contextlib.closing(Client(host_key)) as next_client:
            status, _, raw = next_client.request(EXPORT)
            fresh = document((status, raw), 200)
            if enterprise:
                require(same_object(shared, fresh["object"]) and fresh["ticket"] != preview["opening_ticket"],
                        "independent HTTP session failed to share facts or isolate temporary state")
            else:
                require(fresh["object"]["id"] != shared["id"], "independent HTTP session reused the same object")
    return ["http-urllib", "ssh-paramiko-exec", "ssh-paramiko-pty", "mcp-urllib", "mcp-http-client"]
