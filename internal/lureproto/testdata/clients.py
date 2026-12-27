"""Optional loopback compatibility checks for Python's standard clients."""
import ftplib
import ipaddress
import smtplib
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
    assert smtp.has_extn("help") and not smtp.has_extn("auth")
    assert smtp.noop()[0] == 250
    assert smtp.rset()[0] == 250
    assert smtp.help().startswith(b"EHLO")

print("Python stdlib", ".".join(map(str, sys.version_info[:3])))
