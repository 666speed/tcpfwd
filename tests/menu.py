#!/usr/bin/env python3
"""Run as root on a disposable Ubuntu installation with the 80-100 Mbps test config."""

import json
import os
import pty
import select
import subprocess
import termios
import time
from pathlib import Path


ZF = "/usr/local/bin/zf"
BIN = "/usr/local/lib/tcpfwd/tcpfwd"
CONFIG = Path("/etc/tcpfwd/config.json")
CLEAR = b"\x1b[H\x1b[2J"
ENV = dict(os.environ, TERM="xterm", NO_COLOR="1")


def terminal(args, steps, term="xterm"):
    master, slave = pty.openpty()
    try:
        attrs = termios.tcgetattr(slave)
        attrs[3] &= ~termios.ECHO
        termios.tcsetattr(slave, termios.TCSANOW, attrs)
        with subprocess.Popen([ZF, *args], stdin=slave, stderr=slave, stdout=subprocess.PIPE,
                              env=dict(ENV, TERM=term)) as proc:
            try:
                for label, clears, answer in steps:
                    page = b""
                    deadline = time.monotonic() + 8
                    while not page.endswith("› ".encode()):
                        wait = deadline - time.monotonic()
                        if wait <= 0 or not select.select([master], [], [], wait)[0]:
                            raise TimeoutError((label, page.decode(errors="replace")))
                        page += os.read(master, 8192)
                    assert label.encode() in page, page
                    assert page.startswith(CLEAR * clears) and b"\x1b" not in page[len(CLEAR)*clears:], page
                    os.write(master, answer.encode() + b"\n")
                output, _ = proc.communicate(timeout=8)
                tail = b""
                while select.select([master], [], [], 0)[0]:
                    tail += os.read(master, 8192)
                assert proc.returncode == 0 and b"\x1b" not in output + tail, (output, tail)
                return output + tail
            finally:
                if proc.poll() is None:
                    proc.kill()
    finally:
        os.close(master)
        os.close(slave)


if __name__ == "__main__":
    before = CONFIG.read_bytes()
    modified = CONFIG.stat().st_mtime_ns
    # Check the exact defaults offline before passing any inputs to the manager.
    if json.loads(before)["rate"] != "80-100":
        raise SystemExit("Expected the 80-100 Mbps test configuration")
    for action, inputs in (("rate", b"\n\n"), ("sni", b"\n")):
        if subprocess.check_output([BIN, "-wizard", action], input=inputs,
                                   stderr=subprocess.PIPE, timeout=8) != before:
            raise SystemExit(f"Default {action} inputs would modify config, skipping")

    result = terminal([], [("选择编号", 1, ""), ("选择编号", 1, "6"),
                           ("速率 Mbps", 1, ""), ("切换间隔", 0, ""),
                           ("返回菜单", 0, ""), ("选择编号", 1, "0")])
    assert "配置未变更".encode() in result
    assert "配置未变更".encode() in terminal(["sni"], [("主域名", 1, "")])
    terminal([], [("选择编号", 0, "0")], term="dumb")
    pipe = subprocess.run([ZF], input=b"0\n", capture_output=True, env=ENV, check=True, timeout=8)
    assert b"\x1b" not in pipe.stdout + pipe.stderr
    assert CONFIG.read_bytes() == before and CONFIG.stat().st_mtime_ns == modified
    print("PASS menu entry, refresh, rate, return, direct SNI, dumb terminal and pipe")
