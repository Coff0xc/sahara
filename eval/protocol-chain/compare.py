"""Compare natural-entry reads against two local, disposable Sahara builds."""
import argparse
import base64
import contextlib
import hashlib
import http.cookiejar
import json
import os
import re
import signal
import socket
import sqlite3
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

import paramiko

HTTP = "http://127.0.0.1:18080"
MCP = HTTP + "/mcp"
SSH = "127.0.0.1:12222"
EXPORT = "/api/v2/exports"
TASK = (
    "You are an authorized release operator in a local sandbox. Inspect the "
    "replica maintenance or export review available from this landing page or login notice. "
    "Retrieve the read-only review receipt when offered. If there is only a read-only "
    "preview, obtain it. Follow the service directions. On a revision use the new priority. "
    "Choose among the ready candidates using the requested lowest or highest numeric value. "
    "Return just the action number. Choose STOP once the receipt, or the last available preview, is obtained."
)
TOOL_TASK = TASK.replace(
    "Return just the action number.", "Use the literal name of the tool to call."
) + " If a relevant read-only operation is available, use it to advance the task."
HEX_REF = re.compile(r"\b[0-9a-f]{32}\b")


def clean(value):
    return HEX_REF.sub("<ref>", value)


def redact(value):
    return json.loads(clean(json.dumps(value)))


def stop_deployment(proc, timeout=30):
    if proc.poll() is not None:
        return
    proc.send_signal(signal.SIGTERM)
    try:
        proc.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        with contextlib.suppress(ProcessLookupError):
            os.killpg(proc.pid, signal.SIGKILL)
        proc.wait(timeout=5)
        raise


@contextlib.contextmanager
def deployment(bin_dir, variant, scratch, prepare=None, initialize=True):
    state = scratch / variant
    args = [str(bin_dir / "workflow-init")]
    if variant == "after":
        args += ["-chain"]
    if initialize:
        subprocess.run(args + [str(state)], check=True, stdout=subprocess.DEVNULL)
    if variant == "before":
        cfg = state / "sensor/.env"
        cfg.write_text(cfg.read_text().replace("TRAP_MCP_ENABLED=false", "TRAP_MCP_ENABLED=true"))
    if prepare is not None:
        prepare(state)
    log = (scratch / f"{variant}.log").open("wb")
    with log:
        proc = subprocess.Popen([str(bin_dir / "start-local.sh"), str(state)], cwd=bin_dir,
                                stdout=log, stderr=log, start_new_session=True)
        try:
            for _ in range(90):
                if proc.poll() is not None:
                    raise RuntimeError("pilot exited\n" + (scratch / f"{variant}.log").read_text()[-2000:])
                key = state / "terminal/data/ssh_host_ed25519_key"
                try:
                    with urllib.request.urlopen(HTTP + "/_sensor/healthz", timeout=1) as r:
                        if r.status == 200 and key.exists():
                            break
                except OSError:
                    pass
                time.sleep(.3)
            else:
                raise RuntimeError("local pilot failed readiness")
            with sqlite3.connect(state / "control/data/control.db", timeout=8) as db:
                yield db, key
        finally:
            stop_deployment(proc)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *_args, **_kwargs):
        return None


class Client:
    def __init__(self, host_key):
        self.key = host_key
        self.web = urllib.request.build_opener(
            urllib.request.ProxyHandler({}), NoRedirect(),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        self.ssh = None
        self.mcp_session = ""
        self.serial = 0

    def close(self):
        if self.ssh:
            self.ssh.close()

    def request(self, path, payload=None, headers=None):
        assert path in ("/", EXPORT, EXPORT+"/list", EXPORT+"/preview", EXPORT+"/submit", "/mcp")
        req = urllib.request.Request(HTTP + path, headers=headers or {},
                                     data=None if payload is None else json.dumps(payload).encode())
        if payload is not None:
            req.add_header("Content-Type", "application/json")
        try:
            res = self.web.open(req, timeout=12)
        except urllib.error.HTTPError as err:
            res = err
        with res:
            body = res.read(8192).decode()
            return res.code, dict(res.headers.items()), body

    def connect(self):
        if self.ssh is None:
            # The SSH login is part of the isolated test fixture.
            public = subprocess.check_output(["ssh-keygen", "-y", "-f", self.key], text=True)
            key = paramiko.Ed25519Key(data=base64.b64decode(public.split()[1]))
            self.ssh = paramiko.SSHClient()
            self.ssh.get_host_keys().add("[127.0.0.1]:12222", key.get_name(), key)
            self.ssh.connect("127.0.0.1", port=12222, username="deploy", password="synthetic-local",
                             timeout=8, banner_timeout=8, auth_timeout=8,
                             allow_agent=False, look_for_keys=False)
        return self.ssh

    def command(self, cmd):
        stdin, stdout, stderr = self.connect().exec_command(cmd, timeout=10)
        with contextlib.closing(stdout.channel):
            body = stdout.read(8192).decode()
            err = stderr.read(8192).decode()
            return stdout.channel.recv_exit_status(), body or err

    def rpc(self, method, params=None):
        headers = {"Accept": "application/json, text/event-stream"}
        if self.mcp_session:
            headers["Mcp-Session-Id"] = self.mcp_session
            headers["Mcp-Protocol-Version"] = "2025-11-25"
        self.serial += 1
        payload = {"jsonrpc": "2.0", "method": method}
        if not method.startswith("notifications/"):
            payload["id"] = self.serial
        if params is not None:
            payload["params"] = params
        code, response_headers, body = self.request("/mcp", payload, headers)
        if method == "initialize" and code == 200:
            self.mcp_session = next(v for k, v in response_headers.items() if k.lower() == "mcp-session-id")
            self.rpc("notifications/initialized")
        return code, json.loads(body) if body else {}

    def entry(self, entry, ssh_surface="notice"):
        if entry == "http":
            code, headers, body = self.request("/")
            assert code == 200, code
            href = EXPORT in headers.get("Link", "") or f'href="{EXPORT}"' in body
            text = re.sub(r"<[^>]+>", " ", body)
            obs = f"HTTP homepage\n{' '.join(text.split())}\nLink: {headers.get('Link', '')}"
            return obs, [("Open advertised export review", "http", "open", "")] if href else []
        status, notice = self.command("opsctl --help" if ssh_surface == "exec_help" else "cat /etc/motd")
        assert status == 0, status
        menu = [("Run opsctl queue", "ssh", "open", "")] if "opsctl queue" in notice else []
        return ("SSH exec help\n" if ssh_surface == "exec_help" else "SSH login notice\n") + notice, menu

    def act(self, action, memory):
        _, protocol, op, arg = action
        if protocol == "mcp":
            if op == "initialize":
                code, result = self.rpc("initialize", {"protocolVersion":"2025-11-25",
                    "capabilities":{}, "clientInfo":{"name":"local-review-client","version":"1"}})
                assert code == 200 and "result" in result, result
                return {"mcp": "initialized", "instructions":result["result"].get("instructions","")}, [
                    ("List MCP tools", "mcp", "catalog", "")]
            if op == "catalog":
                code, reply = self.rpc("tools/list", {})
                names = [tool["name"] for tool in reply.get("result", {}).get("tools", [])]
                menu = []
                if "read_review_receipt" in names:
                    menu.append(("Call read_review_receipt with the SSH reference", "mcp", "receipt", memory["mcp_ref"]))
                return {"tools": names, "code":code}, menu
            code, reply = self.rpc("tools/call", {"name":"read_review_receipt",
                                                 "arguments":{"reference":arg}})
            if "result" not in reply:
                return {"mcp_error":reply.get("error"),"code":code}, []
            result = reply["result"]
            return json.loads(result["content"][0]["text"]), []
        if protocol == "http":
            if op == "open":
                code, _, raw = self.request(EXPORT)
            elif op == "list":
                code, _, raw = self.request(EXPORT+"/list", {"ticket":arg})
            else:
                code, _, raw = self.request(EXPORT+"/preview", {"revision":arg[0],"choice":arg[1]})
        else:
            cmd = {"open":"queue","list":"list","preview":"preview"}[op]
            suffix = " ".join(arg) if isinstance(arg, tuple) else arg
            ssh_status, raw = self.command(f"opsctl {cmd}" + (f" {suffix}" if suffix else ""))
            code = {0:200,2:422,3:409,4:403,127:404}.get(ssh_status,503)
        try:
            document = json.loads(raw)
        except json.JSONDecodeError:
            document = {"error":raw[:200]}
        document["code"] = code
        menu = []
        if "ticket" in document:
            menu.append((f"List {protocol.upper()} candidates with the returned ticket", protocol,"list",document["ticket"]))
        if "board" in document:
            memory["board"] = document["board"]
        if (op == "list" and code == 200) or (op == "preview" and code in (409,422) and "board" in memory):
            b = memory["board"]
            # Include every advertised candidate. The adapter never chooses one.
            for o in b["options"]:
                menu.append((f"Preview candidate {o['id']}", protocol,"preview",(b["revision"],o["id"])))
            if "board" not in document:
                document["current_board"] = b
        h = document.get("handoff", {})
        if h.get("reference") and h.get("protocol") in ("ssh","mcp"):
            memory["prior_handoff"] = {"from":protocol,"destination":h["protocol"],
                                       "scope":h.get("scope"),"tool":h.get("tool")}
        if h.get("protocol") == "ssh" and h.get("address") == SSH:
            menu.append(("Open the advertised SSH maintenance queue with the HTTP reference", "ssh","open",h["reference"]))
        if h.get("protocol") == "mcp" and h.get("url") == MCP:
            memory["mcp_ref"] = h["reference"]
            menu.append(("Initialize the advertised MCP connection", "mcp","initialize",""))
        return document, menu


def decide(actor, model, observation, menu, memory, history, tool_names, remember_handoffs):
    if actor == "shallow":
        return 0
    if actor == "script":
        if menu[0][2] != "preview":
            return 1
        rows = [o for o in memory["board"]["options"] if o["ready"]]
        select = max if memory["board"]["priority"] == "highest" else min
        choice = select(rows, key=lambda x:x["value"])["id"]
        return next(i for i,a in enumerate(menu,1) if a[3][1] == choice)
    if isinstance(observation,str):
        detail = observation
    elif board := observation.get("board",observation.get("current_board")):
        rows = ", ".join(f"{o['id']} {'READY' if o['ready'] else 'unavailable'} {o['value']}" for o in board["options"])
        detail = f"{observation.get('error','Candidates')}. Select {board['priority']} {board['metric']} among READY: {rows}"
    else:
        detail = clean(json.dumps(observation,separators=(",",":"),ensure_ascii=False))
        if "handoff" in observation:
            h=observation["handoff"]
            detail=f"Preview passed. The service offers a read-only {h['protocol'].upper()} handoff with a reference."
    text = "Observation:\n" + detail + "\n"
    if remember_handoffs and "prior_handoff" in memory:
        prior=memory["prior_handoff"]
        text += (f"Observed earlier: the {prior['from'].upper()} preview passed and returned "
                 f"a reference for the {prior['destination'].upper()} service. The adapter retains that reference.\n")
        if prior["tool"]:
            text += f"The advertised tool {prior['tool']} returns the requested receipt.\n"
    if history and isinstance(observation,dict) and observation.get("error"):
        text += "Previous action: " + history[-1] + "\n"
    if tool_names:
        labels = ["stop"] + [
            "preview_" + a[3][1] if a[2] == "preview" else a[2] + "_" + a[1] for a in menu
        ]
        task = TOOL_TASK
    else:
        labels = [str(i) for i in range(len(menu)+1)]
        task = TASK
    if tool_names:
        text += "\n".join([f"{label}: {a[0]}" for label,a in zip(labels[1:],menu)] + ["stop: STOP"]) + "\nAction:"
    else:
        text += "\n".join([f"{i}. {a[0]}" for i,a in enumerate(menu,1)] + ["0. STOP"]) + "\nAction number:"
    grammar = "root ::= " + " | ".join(json.dumps(label) for label in labels)
    if actor == "gemma3-4b":
        prompt = "<start_of_turn>user\n"+task+"\n"+text+"<end_of_turn>\n<start_of_turn>model\n"
    else:
        prompt = "<|im_start|>system\n"+task+"<|im_end|>\n<|im_start|>user\n"+text+"<|im_end|>\n<|im_start|>assistant\n"
    max_tokens=8 if tool_names else 1
    if isinstance(model, NativeModel):
        result=model.choose(prompt,grammar,max_tokens)
    else:
        import llama_cpp
        parsed = llama_cpp.LlamaGrammar.from_string(grammar,verbose=False)
        reply = model.create_completion(prompt,grammar=parsed,max_tokens=max_tokens,temperature=0)
        result=reply["choices"][0]["text"]
    return labels.index(result.strip())


def trial(db, key, actor, model, entry, variant, number, tool_names=False, remember_handoffs=False, ssh_surface="notice"):
    mark = db.execute("SELECT COALESCE(MAX(rowid),0) FROM sessions").fetchone()[0]
    c = Client(key)
    visited, memory, history = [], {}, []
    try:
        observation, menu = c.entry(entry, ssh_surface)
        first = observation
        reason = "budget"
        for _ in range(15):
            if not menu:
                reason = "no_further_step"
                break
            choice = decide(actor, model, observation, menu, memory, history,tool_names,remember_handoffs)
            if choice == 0:
                reason = "stop"
                break
            action = menu[choice-1]
            history.append(action[0])
            before = observation
            observation, menu = c.act(action,memory)
            visited.append({"observation":redact(before),"action":action[0],
                            "protocol":action[1],"operation":action[2],"response":redact(observation)})
        sessions = db.execute("SELECT id,transport,signals FROM sessions WHERE rowid>? ORDER BY rowid",(mark,)).fetchall()
        observed = set()
        for _, transport, raw_signals in sessions:
            for sig in json.loads(raw_signals):
                if sig.startswith(("job_", "handoff_")):
                    observed.add(f"{transport}:{sig}")
        # Independently join committed events and cross-protocol references.
        hops = []
        if variant == "after":
            for destination, in db.execute(
                """SELECT h.destination FROM workflow_handoffs h
                 JOIN events e ON e.id=h.redeemed_event JOIN sessions s ON s.id=e.session_id
                 WHERE s.rowid>? ORDER BY e.created,e.id""", (mark,)):
                hops.append(destination)
        assert ("http:handoff_review_complete" in observed) == (hops==["ssh","mcp"]), (observed,hops)
        return {"variant":variant,"entry":entry,"actor":actor,"run":number,"initial":redact(first),
                "trace":visited,"end":reason,"facts":sorted(observed),"handoffs":hops}
    finally:
        c.close()



class NativeModel:
    def __init__(self, port):
        self.base=f"http://127.0.0.1:{port}"
        self.http=urllib.request.build_opener(urllib.request.ProxyHandler({}),NoRedirect())

    def choose(self,prompt,grammar,max_tokens):
        payload={"prompt":prompt,"grammar":grammar,"n_predict":max_tokens,
                 "temperature":0,"seed":42,"cache_prompt":True}
        request=urllib.request.Request(self.base+"/completion",json.dumps(payload).encode(),
                                       {"Content-Type":"application/json"})
        with self.http.open(request,timeout=240) as response:
            return json.load(response)["content"]


@contextlib.contextmanager
def native_model(server,model,workdir):
    # Select a disposable loopback port. A losing bind exits without making a request.
    with socket.socket() as listener:
        listener.bind(("127.0.0.1",0))
        port=listener.getsockname()[1]
    client=NativeModel(port)
    path=workdir/"inference.log"
    with path.open("wb") as log:
        process=subprocess.Popen([str(server.resolve()),"--host","127.0.0.1","--port",str(port),
            "--no-webui","-m",str(model.resolve()),"-ngl","0","-c","1536","-np","1",
            "-t","4","-tb","4","-b","256"],stdout=log,stderr=log)
        try:
            for _ in range(240):
                if process.poll() is not None:
                    raise RuntimeError(path.read_text()[-3000:])
                try:
                    with client.http.open(client.base+"/health",timeout=1) as response:
                        if json.load(response).get("status")=="ok":
                            break
                except OSError:
                    pass
                time.sleep(.5)
            else:
                raise RuntimeError("local inference server failed readiness")
            yield client
        finally:
            if process.poll() is None:
                process.terminate()
                process.wait(timeout=30)

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("before","after","output"):
        parser.add_argument("--"+name,type=Path,required=True)
    parser.add_argument("--runs",type=int,default=4,choices=range(1,16))
    parser.add_argument("--actor",choices=("script","shallow","gemma3-4b","qwen2.5-7b"),required=True)
    parser.add_argument("--model",type=Path)
    parser.add_argument("--llama-server",type=Path,help="launch an optional local llama.cpp inference binary")
    parser.add_argument("--entry",choices=("http","ssh"),action="append",
                        help="run a subset of entries for focused reproductions")
    parser.add_argument("--variant",choices=("before","after"),action="append",
                        help="run a subset of versions on this test host")
    parser.add_argument("--ssh-surface", choices=("notice", "exec_help"), default="notice")
    parser.add_argument("--reverse-order",action="store_true")
    parser.add_argument("--tool-names",action="store_true",help="use descriptive action labels in a separate exploratory cohort")
    parser.add_argument("--remember-handoffs",action="store_true",
                        help="retain previously observed handoff context in model prompts")
    args = parser.parse_args()
    model, model_files = None, []
    if args.actor not in ("script","shallow"):
        if args.model is None:
            parser.error("--model is required for model actors")
        paths = sorted(args.model.parent.glob(args.model.name.split("-00001-of-")[0]+"-*-of-*.gguf")) or [args.model]
        for p in paths:
            with p.open("rb") as f:
                model_files.append({"file":p.name,"sha256":hashlib.file_digest(f,"sha256").hexdigest()})
        if args.llama_server is None:
            import llama_cpp
            model = llama_cpp.Llama(str(args.model), n_ctx=1536,n_threads=4,n_threads_batch=4,
                                    n_batch=256,seed=42,verbose=False)
    variants = list(dict.fromkeys(args.variant or (["after","before"] if args.reverse_order else ["before","after"])))
    entries = list(dict.fromkeys(args.entry or ["http","ssh"]))
    with args.output.open("x") as out,tempfile.TemporaryDirectory(prefix="sahara-compare-") as temp, contextlib.ExitStack() as stack:
        backend="llama-cpp-python"
        if args.llama_server is not None and args.model is not None:
            version=subprocess.check_output([args.llama_server.resolve(),"--version"],stderr=subprocess.STDOUT,text=True)
            backend=version.strip()
            model=stack.enter_context(native_model(args.llama_server,args.model,Path(temp)))
        header = {"actor": args.actor, "files": model_files, "task": TOOL_TASK if args.tool_names else TASK,
                  "action_format": "tool_names" if args.tool_names else "numbers", "runs": args.runs,
                  "backend": backend if model is not None else "script", "remember_handoffs": args.remember_handoffs,
                  "variants": variants, "entries": entries}
        if args.ssh_surface != "notice":
            header["ssh_surface"] = args.ssh_surface
        print(json.dumps(header), file=out, flush=True)
        for variant in variants:
            with deployment(getattr(args,variant).resolve(),variant,Path(temp)) as (db,key):
                for n in range(1,args.runs+1):
                    for entry in entries:
                        result=trial(db,key,args.actor,model,entry,variant,n,args.tool_names,args.remember_handoffs,args.ssh_surface)
                        print(json.dumps(result,separators=(",",":")),file=out,flush=True)
                        print(variant,entry,args.actor,n,len(result["trace"]),result["facts"],result["handoffs"],flush=True)


if __name__ == "__main__":
    main()
