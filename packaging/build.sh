#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:-v1.3.0}
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
mkdir -p dist
for arch in amd64 arm64; do
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -buildvcs=false \
        -ldflags="-s -w -X main.version=$version" -o "dist/tcpfwd-linux-$arch" .
done
(cd dist && sha256sum tcpfwd-linux-amd64 tcpfwd-linux-arm64 > SHA256SUMS)
python3 - "$version" <<'PY'
from pathlib import Path
import sys

def template(name):
    return Path('packaging', name).read_text(encoding='utf-8').rstrip()

def render(name, **values):
    text = template(name)
    for token, value in values.items():
        text = text.replace(f'# @{token}@', value)
    return text

common = template('common.sh')
manager = render('manager.sh', COMMON=common)
installer = render('installer.sh', COMMON=common, MANAGER=manager, UNIT=template('tcpfwd.service'))
installer = installer.replace('@VERSION@', sys.argv[1])
for line in Path('dist/SHA256SUMS').read_text().splitlines():
    checksum, filename = line.split()
    installer = installer.replace('@' + filename.split('-')[-1].upper() + '@', checksum)
Path('install.sh').write_text(installer + '\n', encoding='utf-8')
Path('dist/zf').write_text(manager + '\n', encoding='utf-8')
PY
bash -n install.sh
bash -n dist/zf
chmod +x install.sh dist/zf
