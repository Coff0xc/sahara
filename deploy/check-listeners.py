"""Check a supplied Linux ss -H -lntp snapshot. No network calls or changes."""
import argparse
import ipaddress
import sys


def check(lines, business, ports):
    found = set()
    issues = set()
    for line in lines:
        if not line.strip():
            continue
        fields = line.split(None, 5)
        try:
            if len(fields) < 5 or fields[0] != "LISTEN":
                raise ValueError
            host, raw_port = fields[3].rsplit(":", 1)
            port = int(raw_port)
            host = host.strip("[]").split("%")[0]
            address = ipaddress.ip_address(host if host != "*" else "::")
            if address.version == 6:
                address = address.ipv4_mapped or address
        except ValueError:
            issues.add("unrecognized input, expected ss -H -lntp")
            continue
        if port in {22, 443} and (address.is_unspecified or address == business):
            issues.add(f"{port}: separate management from the business address")
        if port in {9000, 9080, 9081, 9082} and not address.is_loopback:
            issues.add(f"{port}: management upstream must be loopback only")
        if port in ports or port == 9000:
            if '"socat"' in line:
                issues.add(f"{port}: replace the socat relay with a direct listener")
            if port in ports and address != business:
                issues.add(f"{port}: bind the decoy to the dedicated business address")
            if len(fields) < 6 or 'users:(' not in fields[5]:
                issues.add(f"{port}: listener owner unavailable")
            found.add(port)
    for port in ports | {9000}:
        if port not in found:
            issues.add(f"{port}: missing listener, verify any Docker port publishing separately")
    return sorted(issues)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--business-ip", type=ipaddress.IPv4Address, required=True)
    parser.add_argument("--http-port", type=int, default=80)
    parser.add_argument("--ssh-port", type=int, default=2222)
    args = parser.parse_args()
    ip = args.business_ip
    ports = {args.http_port, args.ssh_port}
    if ip.is_loopback or ip.is_unspecified or ip.is_multicast or ip.is_reserved:
        parser.error("expected a dedicated business IPv4 address")
    if len(ports) != 2 or ports & {22, 443, 9000, 9080, 9081, 9082} or not 1 <= min(ports) <= max(ports) <= 65535:
        parser.error("expected two distinct decoy ports outside management listeners")
    errors = check(sys.stdin, ip, ports)
    for error in errors:
        print(error, file=sys.stderr)
    if errors:
        sys.exit(1)
    print("Listener snapshot checks passed. Verify actual source delivery using two independent test clients.")
