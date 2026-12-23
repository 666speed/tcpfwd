#!/usr/bin/env python3
"""15-second full-duplex loopback test: python3 tests/load.py /path/to/tcpfwd."""

import argparse
import hashlib
import random
import socket
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from pathlib import Path

from integration import TIMEOUT, forwarder


CONNECTIONS = 8
LISTENERS = 2
PERIOD = 3
WINDOWS = 5


def run(binary, work, mode):
    # Even streams are uploads, odd streams downloads. Each counter has one writer.
    counts = [0] * (2 * CONNECTIONS)
    stop = threading.Event()

    def send(i, sock):
        rng = random.Random(i)
        digest = hashlib.sha256()
        size = 0
        while not stop.is_set():
            # Cap the queued data so the final drain takes less than one second.
            if size - counts[i] >= 256 * 1024:
                stop.wait(0.005)
                continue
            data = rng.randbytes(65536)
            sock.sendall(data)
            digest.update(data)
            size += len(data)
        sock.shutdown(socket.SHUT_WR)
        return size, digest.digest()

    def read(i, sock):
        digest = hashlib.sha256()
        while data := sock.recv(65536):
            digest.update(data)
            counts[i] += len(data)
        return counts[i], digest.digest()

    def report(label, delta, elapsed):
        up, down = (sum(delta[k::2]) * 8e-6 / elapsed for k in (0, 1))
        print(f"{label:>7}   up {up:6.2f}   down {down:6.2f}   total {up+down:6.2f} Mbps",
              flush=True)
        rates = (up, down) if mode == "each" else (up + down,)
        if min(delta) <= 0 or not all(72 <= rate <= 104 for rate in rates):
            raise AssertionError(f"stalled stream or unexpected aggregate rate in {mode} mode")

    proxy = forwarder(binary, work, rate="80-100", mode=mode, period=PERIOD, listeners=LISTENERS)
    with proxy as (dial, target), ExitStack() as stack:
        pairs = []
        for i in range(CONNECTIONS):
            client = stack.enter_context(dial(i % LISTENERS))
            upstream = stack.enter_context(target.accept()[0])
            upstream.settimeout(TIMEOUT)
            pairs.extend(((client, upstream), (upstream, client)))

        with ThreadPoolExecutor(2 * len(pairs)) as pool:
            readers = [pool.submit(read, i, dst) for i, (_, dst) in enumerate(pairs)]
            previous = counts.copy()
            start = last = time.monotonic()
            try:
                writers = [pool.submit(send, i, src) for i, (src, _) in enumerate(pairs)]
                for window in range(1, WINDOWS + 1):
                    time.sleep(max(0, start + PERIOD * window - time.monotonic()))
                    now, snapshot = time.monotonic(), counts.copy()
                    for task in readers + writers:
                        if task.done():
                            task.result()
                            raise AssertionError("unexpected EOF during sustained traffic")
                    delta = [new - old for new, old in zip(snapshot, previous)]
                    report(f"{(window-1)*PERIOD}-{window*PERIOD}s", delta, now - last)
                    last, previous = now, snapshot
                report("mean", previous, last - start)
            finally:
                stop.set()
            for i, (writer, reader) in enumerate(zip(writers, readers)):
                if writer.result(TIMEOUT) != reader.result(TIMEOUT):
                    raise AssertionError(f"length or hash mismatch on stream {i}")
    print(f"PASS {mode}, {CONNECTIONS} connections across {LISTENERS} listeners, "
          f"all {len(pairs)} streams verified through EOF")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("executable", type=Path)
    parser.add_argument("--mode", choices=("each", "total"), default="each")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as tmp:
        run(args.executable.resolve(strict=True), Path(tmp), args.mode)
