"""Synthetic loopback-only integration with Python 3.12 clients."""
import socket
import sys
import telnetlib

telnet, status = (value.rsplit(":", 1) for value in sys.argv[1:3])
timeline = sys.argv[3:] == ["v2"]
assert telnet[0] == status[0] == "127.0.0.1"

with telnetlib.Telnet(telnet[0], int(telnet[1]), timeout=3) as client:
    assert client.read_until(b"\r\n", 2).startswith(b"220 print-queue")
    if timeline:
        client.write(b"PHASE\r\nNEXT\r\nSHOW renderer\r\nPREV\r\n")
        assert client.read_until(b"\r\n", 2) == b"200 schema=sahara.status.v2 phase=1/4 state=ready\r\n"
        assert client.read_until(b"\r\n", 2) == b"200 schema=sahara.status.v2 phase=2/4 state=degraded\r\n"
        assert client.read_until(b"\r\n", 2) == b"200 renderer state=degraded jobs=11 capacity=12\r\n"
        assert client.read_until(b"\r\n", 2) == b"200 schema=sahara.status.v2 phase=1/4 state=ready\r\n"
    client.write(b"HELP\r\nLIST\r\nSHOW scheduler\r\nQUIT\r\n")
    lines = client.read_all().splitlines()
    assert lines[0].startswith(b"200 HELP STATUS")
    assert lines[1] == b"200 renderer scheduler"
    assert lines[2] == b"200 scheduler state=ready jobs=0 capacity=6"
    assert lines[3] == b"221 Bye."

with socket.create_connection((status[0], int(status[1])), timeout=3) as conn:
    with conn.makefile("rb") as reader:
        assert reader.readline().startswith(b"220 print-queue")
        if timeline:
            conn.sendall(b"PREV\r\nPHASE\r\n")
            assert reader.readline() == b"409 Phase boundary.\r\n"
            assert reader.readline() == b"200 schema=sahara.status.v2 phase=1/4 state=ready\r\n"
        conn.sendall(b"VERSION\r\nQUIT\r\n")
        version = b"2.0.0" if timeline else b"1.4.0"
        assert reader.readline() == b"200 print-queue " + version + b"\r\n"
        assert reader.readline() == b"221 Bye.\r\n"
        assert not reader.read(1)

print("Python stdlib", ".".join(map(str, sys.version_info[:3])))
