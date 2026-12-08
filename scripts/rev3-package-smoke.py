#!/usr/bin/env python3
"""Exercise the actual packaged binaries, through local dnsmasq UDP/53.

Run only in an isolated Linux network namespace with loopback up.
All processes and the TCP sink bind only to loopback.
"""
import json
import os
from pathlib import Path
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time

DIST = Path(sys.argv[1]).resolve()
KEY = "00112233445566778899aabbccddeeff"
DOMAIN = "t.fixture.test"
PROCESSES = []
LOGS = []
ENV = os.environ.copy()
ENV.pop("MULTIDNS_KEY", None)
ENV["MULTIDNS_USERS_JSON"] = json.dumps({"12345678": KEY})


def start(args, directory, name, env=None):
    path = directory / (name + ".log")
    with path.open("wb") as out:
        p = subprocess.Popen(args, stdout=out, stderr=subprocess.STDOUT, env=env)
    PROCESSES.append(p)
    LOGS.append(path)
    return p


def exact(conn, n):
    result = bytearray()
    while len(result) < n:
        chunk = conn.recv(n - len(result))
        if not chunk:
            raise RuntimeError("unexpected EOF")
        result.extend(chunk)
    return bytes(result)


def echo(listener, received):
    conn, _ = listener.accept()
    with conn:
        conn.settimeout(45)
        while True:
            data = conn.recv(65536)
            if not data:
                return
            received.extend(data)
            conn.sendall(data)


def wait_socks(p):
    until = time.monotonic() + 25
    while time.monotonic() < until:
        if p.poll() is not None:
            raise RuntimeError("client exited before readiness")
        try:
            return socket.create_connection(("127.0.0.1", 1080), timeout=1)
        except OSError:
            time.sleep(0.1)
    raise RuntimeError("client did not become ready")


def main():
    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        try:
            assert subprocess.check_output([str(DIST / "multidns-server-linux-amd64"), "-version"], text=True).strip() == "3.0.0-rc5"
            server = start([str(DIST / "multidns-server-linux-amd64"), "-listen", "127.0.0.1:53", "-domain", DOMAIN], directory, "server", ENV)
            resolver = start(["dnsmasq", "--conf-file=/dev/null", "--no-daemon", "--no-resolv", "--no-hosts",
                              "--bind-interfaces", "--listen-address=127.0.0.2", "--port=53",
                              "--server=/" + DOMAIN + "/127.0.0.1#53", "--cache-size=0",
                              "--log-queries", "--log-facility=-"], directory, "resolver")
            with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
                listener.bind(("127.0.0.1", 18080))
                listener.listen(1)
                listener.settimeout(45)
                received = bytearray()
                worker = threading.Thread(target=echo, args=(listener, received), daemon=True)
                worker.start()
                time.sleep(0.3)
                if server.poll() is not None or resolver.poll() is not None:
                    raise RuntimeError("server or resolver failed startup")
                profile = directory / "profile.json"
                profile.write_text(json.dumps({"domain": DOMAIN, "protocol_version": 3,
                    "client_id": "12345678", "key": KEY, "groups": [{"resolvers": ["127.0.0.2"]}],
                    "timeout_ms": 1500, "default_action": "tunnel"}))
                # Explicit TCP compatibility test on actual port 53; both modes
                # are isolated in a network namespace and use local dnsmasq only.
                mode = sys.argv[2] if len(sys.argv) > 2 else "auto"
                assert mode in ("auto", "tcp")
                p = json.loads(profile.read_text())
                p["resolver_settings"] = {"127.0.0.2:53": {"transport": mode}}
                profile.write_text(json.dumps(p))
                print("packaged DNS transport:", mode)
                client = start([str(DIST / "multidns-client-linux-amd64"), "-profile", str(profile),
                                "-listen", "127.0.0.1:1080"], directory, "client")
                with wait_socks(client) as conn:
                    conn.settimeout(45)
                    conn.sendall(bytes([5, 1, 0]))
                    assert exact(conn, 2) == bytes([5, 0]), "SOCKS negotiation"
                    conn.sendall(bytes([5, 1, 0, 1]) + socket.inet_aton("127.0.0.1") + struct.pack("!H", 18080))
                    reply = exact(conn, 10)
                    assert reply[:4] == bytes([5, 0, 0, 1]), "SOCKS CONNECT"
                    payload = bytes(range(256)) * 32
                    start_at = time.monotonic()
                    conn.sendall(payload)
                    assert exact(conn, len(payload)) == payload, "echo corruption"
                    assert bytes(received) == payload, "server sink mismatch"
                    print("Verified", len(payload), "bytes each direction through packaged SOCKS and DNS/UDP53; seconds", round(time.monotonic() - start_at, 3))
                time.sleep(0.2)
                resolver_log = (directory / "resolver.log").read_text(errors="replace")
                assert "forwarded v3h." in resolver_log.lower() and "forwarded v3." in resolver_log.lower(), "no forwarded Rev3 DNS requests"
                print("PASS: real dnsmasq forwarding, authenticated Rev3 handshake, full packaged stream")
        except Exception:
            for path in LOGS:
                print(path.name, path.read_text(errors="replace")[-6000:], file=sys.stderr)
            raise
        finally:
            for p in reversed(PROCESSES):
                if p.poll() is None:
                    p.terminate()
            for p in reversed(PROCESSES):
                try:
                    p.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    p.kill()
                    p.wait()


if __name__ == "__main__":
    main()
