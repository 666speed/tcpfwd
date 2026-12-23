#!/usr/bin/env bash
# Run as root on a disposable, clean Ubuntu 24.04 test host after packaging/build.sh.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $EUID == 0 ]]
for f in /usr/local/bin/zf /usr/local/lib/tcpfwd /etc/tcpfwd /etc/systemd/system/tcpfwd.service /run/tcpfwd.lock; do
    if [[ -e $f || -L $f ]]; then echo "Test requires a clean host; found $f"; exit 1; fi
done
if systemctl cat tcpfwd.service &>/dev/null; then exit 1; fi
tmp=$(mktemp -d)
cleanup() {
    set +e
    if [[ -x /usr/local/bin/zf ]]; then printf 'yes\n' | /usr/local/bin/zf uninstall; fi
    rm -f /etc/tcpfwd/config.json /run/tcpfwd.lock
    rmdir /etc/tcpfwd /usr/local/lib/tcpfwd 2>/dev/null
    rm -rf -- "$tmp"
}
trap cleanup EXIT
export PATH=/usr/local/bin:$PATH
bin=dist/tcpfwd-linux-amd64
if [[ $(dpkg --print-architecture) == arm64 ]]; then bin=dist/tcpfwd-linux-arm64; fi
printf '127.0.0.1\n38443,38444\n127.0.0.1\n39443,39444\ntest.example.com,*.example.org\n80-100\n2\neach\n' |
    "$bin" -wizard init > "$tmp/test.json"
bash install.sh dist "$tmp/test.json"
systemd-analyze verify tcpfwd.service
systemctl is-enabled tcpfwd
systemctl is-active tcpfwd
printf '0\n' | zf
zf check
zf version
zf status
sleep 2.2
systemctl show -p StatusText tcpfwd
printf '127.0.0.1\n38445\n127.0.0.1\n39445\n' | zf add
printf '3\n\n38446\n\n\n' | zf edit
printf '3\nyes\n' | zf delete
printf '%s\n' - | zf sni
printf '0\n' | zf rate
zf list
python3 - <<'PY'
import json, socket
from pathlib import Path

cfg = json.loads(Path('/etc/tcpfwd/config.json').read_text())
assert cfg['sni'] == [] and cfg['rate'] == '0' and len(cfg['rules']) == 2
for i in (0, 1):
    with socket.create_server(('127.0.0.1',39443+i)) as target:
        target.settimeout(4)
        with socket.create_connection(('127.0.0.1',38443+i),timeout=4) as client, target.accept()[0] as upstream:
            upstream.settimeout(4)
            upstream.sendall(b'X')
            assert client.recv(1)==b'X'
            client.sendall(b'Y')
            assert upstream.recv(1)==b'Y'
PY
cp /etc/tcpfwd/config.json "$tmp/prior"
# TEST-NET-1 is not a local address. Check service readiness and rollback.
sed 's/127.0.0.1:38443/192.0.2.211:38443/' "$tmp/prior" > "$tmp/bad"
if zf apply "$tmp/bad"; then echo "Unexpected startup success"; exit 1; fi
cmp /etc/tcpfwd/config.json "$tmp/prior"
systemctl is-active tcpfwd
zf stop
zf start
bash install.sh dist
cmp /etc/tcpfwd/config.json "$tmp/prior"
printf 'yes\n' | zf uninstall
cmp /etc/tcpfwd/config.json "$tmp/prior"
[[ ! -e /usr/local/bin/zf && ! -e /usr/local/lib/tcpfwd/tcpfwd && ! -e /etc/systemd/system/tcpfwd.service ]]
echo "PASS install, zf, two listeners, rollback, restart, upgrade and uninstall"
