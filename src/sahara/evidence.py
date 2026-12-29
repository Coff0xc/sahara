import hashlib
import hmac
import ipaddress
import json
import re
import time
from typing import Any
from urllib.parse import parse_qsl, quote, unquote, urlencode, urlsplit, urlunsplit
from uuid import UUID

from cryptography.fernet import Fernet
from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator


class TerminalCapture(BaseModel):
    model_config = ConfigDict(extra="forbid")
    channel_id: str = Field(default="", pattern=r"^(?:[a-f0-9]{32})?$")
    offset_ms: int = Field(ge=0)
    duration_ms: int = Field(ge=0)
    cwd: str = Field(max_length=256)
    stdin: str = Field(max_length=1024)
    stdout: str = Field(max_length=2048)
    stderr: str = Field(max_length=2048)
    exit_status: int = Field(ge=0, le=255)
    output_truncated: bool = False
    input_rejected: bool = False


class Evidence(BaseModel):
    model_config = ConfigDict(extra="forbid")
    version: int = Field(default=1, ge=1, le=2)
    event_id: UUID
    sensor_id: str = Field(pattern=r"^[a-z0-9-]{1,40}$")
    observed_at: float = Field(gt=0, allow_inf_nan=False)
    peer_ip: str = Field(max_length=64)
    protocol: str = Field(pattern=r"^(http|ssh)$")
    summary: str = Field(max_length=2048)
    input_sha256: str = Field(pattern=r"^[a-f0-9]{64}$")
    indicators: list[str] = Field(default_factory=list, max_length=10)
    terminal: TerminalCapture | None = None

    @field_validator("peer_ip")
    @classmethod
    def validate_peer(cls, value: str) -> str:
        return str(ipaddress.ip_address(value))

    @model_validator(mode="after")
    def terminal_version(self) -> "Evidence":
        if (self.version == 2) != (self.terminal is not None):
            raise ValueError("Terminal evidence requires version 2")
        if self.terminal is not None and self.protocol != "ssh":
            raise ValueError("Terminal evidence requires SSH")
        return self


REDACTED = "[redacted]"
URL_PATTERN = re.compile(r"""https?://[^\s"'<>]+""", re.I)
ASSIGNMENT_KEY = re.compile(
    r"""("(?:[^"\\]|\\.)*"|'[^'\r\n]*'|[a-z0-9_.-]+)[ \t]*[:=][ \t]*""", re.I
)
BEARER = re.compile(r"\bbearer[ \t]+", re.I)
LONG_PASSWORD = re.compile(r"(?:^|[ \t;|&])--password(?:=|[ \t]+)", re.I)
MYSQL = re.compile(r"(?:^|[ \t/;|&])(?:mysql|mysqldump|mariadb|mariadb-dump)(?:[ \t]|$)", re.I)
SHORT_PASSWORD = re.compile(r"(?:^|[ \t;|&])(-p)[^ \t\r\n]", re.I)
PRIVATE_KEY = re.compile(
    r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)",
    re.S,
)
STANDALONE_KEY = re.compile(
    r"(?i)\b(?:sk-[a-z0-9_-]{8,}|(?:AKIA|ASIA)[A-Z0-9]{16}|gh[pousr]_[a-z0-9]{16,}|"
    r"github_pat_[a-z0-9_]{16,}|xox[baprs]-[a-z0-9-]{12,})"
)


def sensitive_key(key: str, structured: bool = False) -> bool:
    key = key.lower()
    if key.endswith(("_key", "-key", "_pwd")):
        return True
    key = re.sub(r"[_\-.]", "", key)
    return (key in {"key", "pwd", "jwt", "sid", "session"} or (structured and key == "auth")
            or any(name in key for name in (
                "password", "passwd", "passphrase", "secret", "token", "apikey",
                "authorization", "cookie", "credential", "privatekey", "accesskey",
                "sessionid", "sessionkey",
            )))


def credential_boundary(line: str, spans: list[tuple[int, int]]) -> int | None:
    end = None
    for match in ASSIGNMENT_KEY.finditer(line):
        if any(start <= match.start() < stop for start, stop in spans):
            continue
        key = match.group(1)
        if key.startswith('"'):
            try:
                key = json.loads(key)
            except ValueError:
                pass
        key = key.strip("\"'")
        metadata = (
            line.startswith("AI API ") and match.start() >= len("AI API ")
            and any(line[match.end():].startswith(kind + " outcome=")
                    for kind in ("none", "planted", "unknown_key"))
        )
        if sensitive_key(key) or (key.lower() == "auth" and not metadata):
            end = match.end()
            break
    for pattern in (BEARER, LONG_PASSWORD):
        value_match = pattern.search(line)
        if value_match and (end is None or value_match.end() < end):
            end = value_match.end()
    if MYSQL.search(line):
        short_match = SHORT_PASSWORD.search(line)
        if short_match and (end is None or short_match.end(1) < end):
            end = short_match.end(1)
    return end


def redact_url(raw: str) -> str:
    try:
        legacy = raw.replace("://[redacted]@", "://%5Bredacted%5D@", 1)
        parsed = urlsplit(legacy)
        if not parsed.hostname:
            return REDACTED
        if any(STANDALONE_KEY.search(part) for part in
               (parsed.hostname, unquote(parsed.path), unquote(parsed.fragment))):
            return REDACTED
        netloc = parsed.netloc
        changed = legacy != raw
        if "@" in netloc:
            netloc = "%5Bredacted%5D@" + netloc.rsplit("@", 1)[1]
            changed = True
        query = parsed.query
        if query:
            items = []
            for key, value in parse_qsl(query, keep_blank_values=True, strict_parsing=True):
                if STANDALONE_KEY.search(key):
                    return REDACTED
                if sensitive_key(key, structured=True):
                    clean = REDACTED
                else:
                    end = credential_boundary(value, [])
                    clean = value if end is None else value[:end] + REDACTED
                    clean = STANDALONE_KEY.sub(REDACTED, clean)
                changed = changed or clean != value
                items.append((key, clean))
            if changed:
                query = urlencode(items)
        fragment = parsed.fragment
        decoded_fragment = unquote(fragment)
        end = credential_boundary(decoded_fragment, [])
        if end is not None:
            fragment = quote(decoded_fragment[:end] + REDACTED, safe="=")
            changed = True
        return urlunsplit((parsed.scheme, netloc, parsed.path, query, fragment)) if changed else raw
    except ValueError:
        return REDACTED


def redact_plain(value: str) -> str:
    result = []
    continuation = False
    for line in PRIVATE_KEY.sub(REDACTED, value).split("\n"):
        if continuation and line.startswith((" ", "\t")):
            result.append(REDACTED)
            continue
        spans = [match.span() for match in URL_PATTERN.finditer(line)]
        end = credential_boundary(line, spans)
        continuation = end is not None
        if end is not None:
            line = line[:end] + REDACTED
        result.append(STANDALONE_KEY.sub(REDACTED, URL_PATTERN.sub(
            lambda match: redact_url(match.group()), line
        )))
    return "\n".join(result)


def redact_json(value: Any) -> Any:
    if isinstance(value, dict):
        return {
            (REDACTED if STANDALONE_KEY.search(key) else key):
            (REDACTED if sensitive_key(key, structured=True) or STANDALONE_KEY.search(key)
             else redact_json(item))
            for key, item in value.items()
        }
    if isinstance(value, list):
        return [redact_json(item) for item in value]
    if isinstance(value, str):
        return redact_plain(value)
    return value


def redact(value: str, limit: int = 2048) -> str:
    trimmed = value.strip()
    duplicate = False

    def unique_pairs(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
        nonlocal duplicate
        result = dict(pairs)
        duplicate = duplicate or len(result) != len(pairs)
        return result

    if trimmed.startswith(("{", "[")):
        try:
            decoded = json.loads(trimmed, object_pairs_hook=unique_pairs)
        except (ValueError, RecursionError):
            pass
        else:
            try:
                cleaned = redact_json(decoded)
            except RecursionError:
                return REDACTED
            if duplicate or cleaned != decoded:
                return json.dumps(cleaned, ensure_ascii=False, separators=(",", ":"))[:limit]
            return value[:limit]
    return redact_plain(value)[:limit]


def safe_indicator(host: str) -> bool:
    if STANDALONE_KEY.search(host):
        return False
    try:
        ipaddress.ip_address(host)
        return "%" not in host
    except ValueError:
        name = host.removesuffix(".")
        return 0 < len(name) <= 253 and all(
            re.fullmatch(r"[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?", label)
            for label in name.split(".")
        )


def redact_for_export(value: dict[str, Any]) -> dict[str, Any]:
    result = dict(value)
    result["summary"] = redact(result["summary"])
    result["indicators"] = [
        host for host in result.get("indicators", []) if safe_indicator(host)
    ]
    terminal = result.get("terminal")
    if terminal is not None:
        result["terminal"] = dict(terminal)
        for name, limit in (("cwd", 256), ("stdin", 1024), ("stdout", 2048), ("stderr", 2048)):
            result["terminal"][name] = redact(terminal[name], limit)
    return result


def capture(
    key: str,
    peer: str,
    protocol: str,
    summary: str,
    raw: str,
    event_id: UUID,
    sensor_id: str,
    terminal: TerminalCapture | None = None,
) -> str:
    if not key:
        return ""
    indicators = []
    for match in re.finditer(r"https?://[^\s\"'<>]+", raw[:16384], re.I):
        try:
            host = urlsplit(match.group()).hostname
        except ValueError:
            continue
        if host and safe_indicator(host) and host not in indicators:
            indicators.append(host)
        if len(indicators) == 10:
            break
    value = Evidence(
        version=2 if terminal is not None else 1,
        event_id=event_id,
        sensor_id=sensor_id,
        observed_at=time.time(),
        peer_ip=peer,
        protocol=protocol,
        summary=redact(summary)[:256] if terminal is not None else redact(summary),
        input_sha256=hashlib.sha256(raw.encode()).hexdigest(),
        indicators=indicators,
        terminal=terminal.model_copy(update={
            name: redact(getattr(terminal, name), limit)
            for name, limit in (("cwd", 256), ("stdin", 1024), ("stdout", 2048), ("stderr", 2048))
        }) if terminal is not None else None,
    )
    sealed = Fernet(key).encrypt(value.model_dump_json(exclude_none=True).encode()).decode()
    if len(sealed) > 14336:
        raise ValueError("Evidence exceeds encrypted envelope limit")
    return sealed


def open_evidence(key: str, sealed: str) -> dict[str, Any]:
    value = Evidence.model_validate_json(Fernet(key).decrypt(sealed.encode()))
    return json.loads(value.model_dump_json())  # type: ignore[no-any-return]


def sign_report(key: bytes, payload: dict[str, Any]) -> dict[str, Any]:
    from sahara.store import canonical

    body = canonical(payload).encode()
    return {
        "payload": payload,
        "sha256": hashlib.sha256(body).hexdigest(),
        "signature": hmac.new(key, b"investigation-v1:" + body, hashlib.sha256).hexdigest(),
        "signature_algorithm": "HMAC-SHA256",
    }


def verify_report(key: bytes, report: dict[str, Any]) -> bool:
    payload = report.get("payload")
    if not isinstance(payload, dict) or payload.get("format") != "sahara-investigation-v1":
        return False
    expected = sign_report(key, payload)
    return all(
        isinstance(report.get(field), str)
        and hmac.compare_digest(report[field].encode(), expected[field].encode())
        for field in ("sha256", "signature", "signature_algorithm")
    )
