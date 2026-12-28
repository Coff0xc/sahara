"""Optional loopback compatibility checks for Python's standard clients."""
import ftplib
import ipaddress
import smtplib
import ssl
import sys


def fixture(address):
    host, port = address.rsplit(":", 1)
    if not ipaddress.ip_address(host).is_loopback:
        raise ValueError("loopback required")
    return host, int(port)


with ftplib.FTP(timeout=3) as ftp:
    ftp.connect(*fixture(sys.argv[1]))
    assert "UTF8" in ftp.sendcmd("FEAT")
    assert ftp.sendcmd("USER anonymous").startswith("230")
    assert ftp.pwd() == "/"
    ftp.cwd("public")
    assert ftp.pwd() == "/public"
    ftp.cwd("..")
    assert ftp.pwd() == "/"
    ftp.voidcmd("NOOP")

with smtplib.SMTP(*fixture(sys.argv[2]), local_hostname="client.invalid", timeout=3) as smtp:
    assert smtp.ehlo()[0] == 250
    assert smtp.has_extn("help") and not smtp.has_extn("auth") and not smtp.has_extn("starttls")
    assert smtp.noop()[0] == 250
    assert smtp.rset()[0] == 250
    assert smtp.help().startswith(b"EHLO")

# Each run receives only the new public fixture root on standard input.
trust = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
trust.minimum_version = ssl.TLSVersion.TLSv1_2
assert trust.check_hostname and trust.verify_mode == ssl.CERT_REQUIRED and not trust.get_ca_certs()
trust.load_verify_locations(cadata=sys.stdin.buffer.read(32769).decode("ascii"))
assert len(trust.get_ca_certs()) == 1
with smtplib.SMTP(*fixture(sys.argv[3]), local_hostname="client.invalid", timeout=3) as smtp:
    assert smtp.ehlo()[0] == 250
    assert smtp.has_extn("starttls") and not smtp.has_extn("auth")
    assert smtp.starttls(context=trust)[0] == 220
    assert smtp.sock.version() in ("TLSv1.2", "TLSv1.3") and smtp.sock.getpeercert()
    assert smtp.ehlo()[0] == 250
    assert smtp.has_extn("help") and not smtp.has_extn("auth") and not smtp.has_extn("starttls")
    assert smtp.noop()[0] == 250
    assert smtp.rset()[0] == 250
    assert b"STARTTLS" not in smtp.help()

print("Python stdlib", ".".join(map(str, sys.version_info[:3])))
