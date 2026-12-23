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
printf '38443,38444\n127.0.0.1\n39443,39444\ntest.example.com,*.example.org\n80-100\n2\n' |
    "$bin" -wizard init > "$tmp/test.json"
# Check the wizard defaults, then restrict all live tests to loopback.
python3 - "$tmp/test.json" <<'PY'
import json, sys
from pathlib import Path

path = Path(sys.argv[1])
cfg = json.loads(path.read_text())
assert 'mode' not in cfg and cfg['rate'] == '80-100' and cfg['period'] == 2
assert [r['listen'] for r in cfg['rules']] == ['0.0.0.0:38443', '0.0.0.0:38444']
for rule in cfg['rules']:
    rule['listen'] = rule['listen'].replace('0.0.0.0:', '127.0.0.1:')
cfg['mode'] = 'each'  # Simulate a pre-1.2 config at installation time.
path.write_text(json.dumps(cfg))
PY
bash install.sh dist "$tmp/test.json"
python3 - "$tmp/test.json" <<'PY'
import json, sys
from pathlib import Path
expected = json.loads(Path(sys.argv[1]).read_text())
del expected['mode']
assert json.loads(Path('/etc/tcpfwd/config.json').read_text()) == expected
PY
systemd-analyze verify tcpfwd.service
systemctl is-enabled tcpfwd
systemctl is-active tcpfwd
python3 -B tests/menu.py
printf '0\n' | zf
zf check
zf version
zf status
sleep 2.2
systemctl show -p StatusText tcpfwd
check_stopped_config() {
    [[ $(systemctl show -p ActiveState --value tcpfwd) == inactive ]]
    python3 - "$@" <<'PY'
import json, sys
from pathlib import Path

rules = json.loads(Path('/etc/tcpfwd/config.json').read_text())['rules']
assert [r['listen'] for r in rules] == sys.argv[1:], rules
assert [r['target'] for r in rules] == [f'127.0.0.1:{39443+i}' for i in range(len(rules))], rules
PY
}
zf stop
stopped_config=$(sha256sum /etc/tcpfwd/config.json)
bash install.sh dist
[[ $(systemctl is-enabled tcpfwd) == disabled ]]
[[ $(sha256sum /etc/tcpfwd/config.json) == "$stopped_config" ]]
[[ $(systemctl show -p ActiveState --value tcpfwd) == inactive ]]
printf '160-190\n15\n' | zf rate
python3 - <<'PY'
import json
from pathlib import Path
cfg = json.loads(Path('/etc/tcpfwd/config.json').read_text())
assert cfg['rate'] == '160-190' and cfg['period'] == 15 and 'mode' not in cfg
PY
check_stopped_config 127.0.0.1:38443 127.0.0.1:38444
printf '\n20-30\n' | zf rate
python3 - <<'PY'
import json
from pathlib import Path
cfg = json.loads(Path('/etc/tcpfwd/config.json').read_text())
assert cfg['rate'] == '160-190' and cfg['period'] == '20-30', cfg
PY
cp /etc/tcpfwd/config.json "$tmp/ranged"
printf '\n\n' | zf rate
cmp /etc/tcpfwd/config.json "$tmp/ranged"
if printf '80-100\n30-20\n' | zf rate; then
    echo "Unexpected success for a reversed interval"
    exit 1
fi
cmp /etc/tcpfwd/config.json "$tmp/ranged"
check_stopped_config 127.0.0.1:38443 127.0.0.1:38444
printf '38445\n127.0.0.1\n39445\n' | zf add
check_stopped_config 127.0.0.1:38443 127.0.0.1:38444 0.0.0.0:38445
printf '3\n38446\n\n\n' | zf edit
check_stopped_config 127.0.0.1:38443 127.0.0.1:38444 0.0.0.0:38446
printf '3\nyes\n' | zf delete
check_stopped_config 127.0.0.1:38443 127.0.0.1:38444
printf '1\n38447\n\n\n' | zf edit
check_stopped_config 127.0.0.1:38447 127.0.0.1:38444
printf '1\n38443\n\n\n' | zf edit
check_stopped_config 127.0.0.1:38443 127.0.0.1:38444
# All unrelated wizard operations must preserve the interval range.
cmp /etc/tcpfwd/config.json "$tmp/ranged"
zf start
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
pid=$(systemctl show -p MainPID --value tcpfwd)
[[ $pid -gt 0 ]]
bash install.sh dist
bash install.sh --menu-only
[[ $(systemctl show -p MainPID --value tcpfwd) == "$pid" ]]
cmp /etc/tcpfwd/config.json "$tmp/prior"
printf 'yes\n' | zf uninstall
cmp /etc/tcpfwd/config.json "$tmp/prior"
[[ ! -e /usr/local/bin/zf && ! -e /usr/local/lib/tcpfwd/tcpfwd && ! -e /etc/systemd/system/tcpfwd.service ]]
echo "PASS install, zf, two listeners, rollback, restart, upgrade and uninstall"
