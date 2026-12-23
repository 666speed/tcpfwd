#!/usr/bin/env python3
"""Show how the 200 Mbps budget moves between client uploads and downloads."""

import argparse
import socket
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from integration import TIMEOUT, forwarder


def run(binary, work):
    with forwarder(binary, work, rate="200") as (dial, target), dial() as client, target.accept()[0] as upstream:
        upstream.settimeout(TIMEOUT)
        counts = [0, 0]
        stop = threading.Event()
        uploading = threading.Event()

        def send(sock, paced):
            if paced:
                uploading.wait()
            start = time.monotonic()
            # Upload 62,500 bytes every 10 ms (50 Mbps). Download as fast as possible.
            block = bytes(62500)
            n = 0
            while not stop.is_set():
                sock.sendall(block)
                n += 1
                if paced:
                    stop.wait(max(0, start + n / 100 - time.monotonic()))
            sock.shutdown(socket.SHUT_WR)

        def receive(sock, i):
            while data := sock.recv(65536):
                counts[i] += len(data)

        with ThreadPoolExecutor(4) as pool:
            jobs = [pool.submit(receive, upstream, 0), pool.submit(receive, client, 1),
                    pool.submit(send, client, True), pool.submit(send, upstream, False)]
            try:
                for phase in ("download only", "upload at 50 Mbps"):
                    if phase == "upload at 50 Mbps":
                        uploading.set()
                    time.sleep(0.25)
                    before = counts.copy()
                    start = time.monotonic()
                    time.sleep(3)
                    elapsed = time.monotonic() - start
                    up, down = [(new - old) * 8e-6 / elapsed for new, old in zip(counts, before)]
                    print(f"{phase}: up {up:.2f}, down {down:.2f}, total {up+down:.2f} Mbps")
                    assert 180 < up + down < 204
                    if uploading.is_set():
                        assert 46 < up < 54 and 130 < down < 158
                    else:
                        assert up == 0
            finally:
                stop.set()
                uploading.set()
            for job in jobs:
                job.result(TIMEOUT)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("executable", type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as tmp:
        run(args.executable.resolve(strict=True), Path(tmp))
