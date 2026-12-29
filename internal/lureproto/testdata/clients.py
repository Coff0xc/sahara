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
    assert ftp.sendcmd("OPTS UTF8 ON").startswith("200")
    assert ftp.sendcmd("SYST").startswith("215")
    assert ftp.sendcmd("HELP CWD").startswith("214")
    assert ftp.sendcmd("STAT").startswith("211")
    assert ftp.sendcmd("USER anonymous").startswith("230")
    assert ftp.pwd() == "/"
    assert ftp.sendcmd("TYPE A N").startswith("200")
    assert ftp.sendcmd("TYPE I").startswith("200")
    assert ftp.sendcmd("TYPE L 08").startswith("200")
    assert ftp.sendcmd("MODE S").startswith("200")
    assert ftp.sendcmd("STRU F").startswith("200")
    assert "TYPE L 8" in ftp.sendcmd("STAT")
    assert ftp.sendcmd("ABOR").startswith("225")
    ftp.cwd("public")
    assert ftp.pwd() == "/public"
    assert '"/public"' in ftp.sendcmd("XPWD")
    assert ftp.sendcmd("CDUP").startswith("250")
    assert ftp.pwd() == "/"
    assert ftp.sendcmd("REIN").startswith("220")
    try:
        ftp.pwd()
    except ftplib.error_perm as error:
        assert str(error).startswith("530")
    else:
        raise AssertionError("FTP session remained logged in after REIN")
    assert ftp.sendcmd("USER anonymous").startswith("230")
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
