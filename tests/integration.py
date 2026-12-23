#!/usr/bin/env python3
"""Run with python3 tests/integration.py /path/to/tcpfwd on Ubuntu."""

import argparse
import json
import select
import socket
import ssl
import subprocess
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack, contextmanager
from pathlib import Path


HOST = "127.0.0.1"
TIMEOUT = 8
DOMAIN = "test.example.com"


@contextmanager
def forwarder(exe, work, *, rate="80-100", sni=(), period=1, listeners=1, legacy=False):
    """Start a real proxy. The first test connection doubles as a readiness check."""
    with socket.create_server((HOST, 0)) as target:
        target.settimeout(TIMEOUT)
        # Reserve every listener simultaneously to ensure all ports are distinct.
        with ExitStack() as reserved:
            addresses = [reserved.enter_context(socket.create_server((HOST, 0))).getsockname()
                         for _ in range(listeners)]
            dest = f"{HOST}:{target.getsockname()[1]}"
            rules = [dict(listen=f"{host}:{port}", target=dest) for host, port in addresses]
            config = work / "config.json"
            settings = dict(sni=sni, rate=rate, period=period, rules=rules)
            if legacy:
                settings["mode"] = "each"
            config.write_text(json.dumps(settings))
        command = [exe, "-config", config]
        subprocess.run([*command, "-check"], check=True, timeout=TIMEOUT)
        with subprocess.Popen(command) as process:
            def dial(listener=0):
                deadline = time.monotonic() + TIMEOUT
                while process.poll() is None:
                    try:
                        return socket.create_connection(addresses[listener], timeout=TIMEOUT)
                    except ConnectionRefusedError:
                        if time.monotonic() >= deadline:
                            raise
                        time.sleep(0.02)
                raise RuntimeError(f"proxy exited with code {process.returncode}")

            try:
                yield dial, target
            finally:
                process.terminate()
                try:
                    process.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    process.kill()
                    raise


def receive(sock, expected):
    data = memoryview(expected)
    while data:
        block = sock.recv(min(65536, len(data)))
        if not block or data[:len(block)] != block:
            raise AssertionError("truncated or corrupted TCP stream")
        data = data[len(block):]
    return time.monotonic()


def test_tls(exe, work):
    cert, key = work / "cert.pem", work / "key.pem"
    allowed = [DOMAIN, "www." + DOMAIN, "one.two.three." + DOMAIN]
    sans = ",".join("DNS:" + name for name in allowed)
    subprocess.run([
        "openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
        "-nodes", "-days", "1", "-subj", f"/CN={DOMAIN}", "-addext", f"subjectAltName={sans}",
        "-keyout", key, "-out", cert,
    ], check=True, timeout=TIMEOUT)
    server = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    server.load_cert_chain(cert, key)
    seen = []
    server.sni_callback = lambda sock, name, ctx: seen.append(name)
    client = ssl.create_default_context(cafile=str(cert))
    with forwarder(exe, work, sni=[DOMAIN], listeners=2) as (dial, target):
        client.check_hostname = False  # Let the proxy decide, even for missing SNI.
        for i in range(2):
            for name in ("evil" + DOMAIN, "foo.not-" + DOMAIN, DOMAIN + ".invalid", "example.com", None):
                try:
                    with dial(i) as conn, client.wrap_socket(conn, server_hostname=name):
                        raise AssertionError(f"unexpected TLS success for {name!r}")
                except (ConnectionResetError, BrokenPipeError, ssl.SSLError):
                    pass
            with dial(i) as conn:
                try:
                    conn.sendall(b"GET / HTTP/1.1\r\nHost: test.example.com\r\n\r\n")
                    assert conn.recv(1) == b"", "plaintext was accepted"
                except ConnectionResetError:
                    pass
        assert not select.select([target], [], [], 0.1)[0], "rejected traffic reached the target"

        def respond():
            with target.accept()[0] as sock:
                sock.settimeout(TIMEOUT)
                with server.wrap_socket(sock, server_side=True) as tls:
                    receive(tls, b"request")
                    tls.sendall(b"response")

        client.check_hostname = True
        with ThreadPoolExecutor(1) as pool:
            for i in range(2):
                for name in allowed:
                    response = pool.submit(respond)
                    with dial(i) as conn, client.wrap_socket(conn, server_hostname=name) as tls:
                        tls.sendall(b"request")
                        receive(tls, b"response")
                    response.result()
        assert seen == allowed * 2, f"upstream saw SNI {seen}"
    print("PASS 2 ports, bare and nested SNI accepted, near matches / missing SNI / plaintext blocked")


def test_half_close(exe, work):
    # Span at least two update intervals without relying on particular random draws.
    reply = b"x" * 2_750_000
    with forwarder(exe, work, rate="8-10") as (dial, target), dial() as client:
        client.sendall(b"query")
        client.shutdown(socket.SHUT_WR)
        with target.accept()[0] as upstream:
            upstream.settimeout(TIMEOUT)
            receive(upstream, b"query")
            assert upstream.recv(1) == b"", "missing request EOF"
            start = time.monotonic()
            with ThreadPoolExecutor(1) as pool:
                sent = pool.submit(upstream.sendall, reply)
                elapsed = receive(client, reply) - start
                sent.result()
            upstream.shutdown(socket.SHUT_WR)
            assert client.recv(1) == b"", "missing response EOF"
            assert 2.0 <= elapsed <= 3.6, f"8-10 Mbps transfer took {elapsed:.3f}s"
    print(f"PASS raw TCP half-close, 8-10 Mbps range over 1s periods ({22/elapsed:.2f} Mbps)")


def test_unlimited(exe, work):
    with forwarder(exe, work, rate="0") as (dial, target), dial() as client:
        with target.accept()[0] as upstream, ThreadPoolExecutor(1) as pool:
            upstream.settimeout(TIMEOUT)
            for source, dest, payload in (
                (client, upstream, bytes(range(256)) * 4096),
                (upstream, client, bytes(reversed(range(256))) * 4096),
            ):
                sent = pool.submit(source.sendall, payload)
                receive(dest, payload)
                sent.result()
                source.shutdown(socket.SHUT_WR)
                assert dest.recv(1) == b"", "missing EOF in unlimited mode"
    print("PASS unlimited mode, 1 MiB verified in each direction")


def test_duplex(exe, work, *, legacy=False):
    # Four simultaneous 4 Mbit streams share one 8 Mbps budget, including on upgrades.
    label = "legacy each config" if legacy else "current config"
    proxy = forwarder(exe, work, rate="8", listeners=2, legacy=legacy)
    with proxy as (dial, target), ExitStack() as stack:
        streams = []
        for i in range(2):
            client = stack.enter_context(dial(i))
            upstream = stack.enter_context(target.accept()[0])
            upstream.settimeout(TIMEOUT)
            streams.append((client, upstream, bytes([i]) * 500_000))
            streams.append((upstream, client, bytes([i + 2]) * 500_000))
        with ThreadPoolExecutor(8) as pool:
            reads = [pool.submit(receive, dst, data) for _, dst, data in streams]
            start = time.monotonic()
            writes = [pool.submit(src.sendall, data) for src, _, data in streams]
            for write in writes:
                write.result()
            up, down = [max(r.result() for r in reads[k::2]) - start for k in (0, 1)]
        elapsed = max(up, down)
        assert 1.85 <= elapsed <= 2.9, (label, up, down)
    print(f"PASS {label}, 2 listeners sharing 8 Mbps, up {8/elapsed:.2f}, down {8/elapsed:.2f}, "
          f"combined {16/elapsed:.2f} Mbps")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("executable", type=Path)
    binary = parser.parse_args().executable.resolve(strict=True)
    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        test_tls(binary, directory)
        test_unlimited(binary, directory)
        test_half_close(binary, directory)
        test_duplex(binary, directory)
        test_duplex(binary, directory, legacy=True)
