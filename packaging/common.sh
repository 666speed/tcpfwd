unit=tcpfwd.service
service_file=/etc/systemd/system/tcpfwd.service
binary=/usr/local/lib/tcpfwd/tcpfwd
manager=/usr/local/bin/zf
config=/etc/tcpfwd/config.json

die() { echo "错误 $*" >&2; exit 1; }
require_root() {
    [[ $EUID == 0 ]] || die "请使用 sudo 运行"
    [[ -d /run/systemd/system ]] || die "需要运行中的 systemd"
}

# Clear only the visible screen. Leave scrollback and shell history intact.
clear_page() {
    if [[ -t 0 && -t 2 && ${TERM:-dumb} != dumb ]]; then
        printf '\033[H\033[2J' >&2
    fi
}

# Use a private working directory. Roll back the files and service state if
# any step between snapshot and commit fails, including a failed port bind.
pending=0
active=0
enabled=0
staged_file=
touch_service=1
files=()
cleanup() {
    local rc=$? file
    trap - EXIT
    set +e
    if [[ -n $staged_file ]]; then rm -f -- "$staged_file"; fi
    if (( pending )); then
        echo "应用失败，正在恢复原有文件与服务状态。" >&2
        if (( touch_service )); then
            systemctl stop "$unit" 2>/dev/null
            if (( ! enabled )); then systemctl disable "$unit" 2>/dev/null; fi
        fi
        for file in "${files[@]}"; do
            if [[ -e "$tmp/backup$file" ]]; then
                cp -a --remove-destination "$tmp/backup$file" "$file" || echo "恢复 $file 失败" >&2
            else
                rm -f -- "$file"
            fi
        done
        if (( touch_service )); then
            systemctl daemon-reload
            systemctl reset-failed "$unit" 2>/dev/null
            if (( enabled )); then systemctl enable "$unit"; fi
            if (( active )); then systemctl start "$unit" || echo "请检查 journalctl -u $unit" >&2; fi
        fi
    fi
    rm -rf -- "$tmp"
    exit "$rc"
}
begin() {
    umask 077
    exec 9>/run/tcpfwd.lock
    flock -n 9 || die "另一项操作正在进行"
    tmp=$(mktemp -d /tmp/tcpfwd.XXXXXXXX)
    trap cleanup EXIT
    trap 'exit 130' INT TERM HUP
}
snapshot() {
    files=("$@")
    local file
    mkdir -p "$tmp/backup"
    for file in "${files[@]}"; do
        if [[ -e "$file" ]]; then cp -a --parents "$file" "$tmp/backup"; fi
    done
    if systemctl is-active --quiet "$unit"; then active=1; fi
    if systemctl is-enabled --quiet "$unit" 2>/dev/null; then enabled=1; fi
    pending=1
}
put() {
    staged_file=$(mktemp "$2.XXXXXXXX")
    install -m "$3" -- "$1" "$staged_file"
    mv -fT -- "$staged_file" "$2"
    staged_file=
}
activate() {
    systemctl reset-failed "$unit" 2>/dev/null || true
    if ! systemctl restart "$unit"; then
        journalctl -u "$unit" -n 12 --no-pager >&2 || true
        die "服务启动失败，请检查监听 IP 和端口是否可用"
    fi
}
