#!/usr/bin/env bash
# github.com/666speed/tcpfwd manager
set -Eeuo pipefail
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
# @COMMON@

help_text() {
    echo "用法  zf [list|status|add|edit|delete|sni|rate|check|apply 文件|logs|start|stop|restart|uninstall|version]"
    echo "直接执行 zf 打开管理菜单。应用配置会重启服务，已有连接需要重连。"
}

cmd=${1:-menu}
case "$cmd" in
    -h|--help|help) help_text; exit 0 ;;
    version|--version) exec "$binary" -version ;;
esac
if (( EUID != 0 )); then exec /usr/bin/sudo -- "$manager" "$@"; fi
require_root
update_width() {
    if [[ -t 0 ]]; then
        read -r _ ZF_COLUMNS < <(stty size 2>/dev/null) || ZF_COLUMNS=68
        export ZF_COLUMNS
    fi
}
if [[ $cmd == menu ]]; then
    actions=(exit status add edit delete sni rate logs restart start stop uninstall)
    while true; do
        update_width
        clear_page
        ZF_STATE=$(systemctl show "$unit" -p ActiveState --value)
        ZF_STATUS=$(systemctl show "$unit" -p StatusText --value)
        ZF_ENABLED=$(systemctl show "$unit" -p UnitFileState --value)
        export ZF_STATE ZF_STATUS ZF_ENABLED
        "$binary" -wizard menu
        read -r choice || exit 0
        case "$choice" in
            0|q|Q) exit 0 ;;
            "") continue ;;
            [1-9]|10|11)
                # A separate process owns each change's lock and rollback trap.
                if ZF_FROM_MENU=1 "$manager" "${actions[choice]}"; then
                    [[ $choice == 11 ]] && exit 0
                elif [[ ! -t 0 ]]; then
                    exit 1
                fi
                ;;
            *) echo "  请输入 0 到 11 之间的编号" >&2 ;;
        esac
        [[ -t 0 ]] || exit 0
        read -rp "  回车返回菜单，输入 0 退出 › " again || exit 0
        [[ $again != 0 ]] || exit 0
    done
fi
update_width
if [[ ${ZF_FROM_MENU:-} == 1 || $cmd =~ ^(add|edit|delete|sni|rate|uninstall)$ ]]; then
    clear_page
fi
case "$cmd" in
    list) "$binary" -wizard list ;;
    check) "$binary" -check -config "${2:-$config}" ;;
    status) systemctl status --full --no-pager "$unit" ;;
    logs) journalctl -u "$unit" -n 80 --no-pager ;;
    add|edit|delete|sni|rate|apply)
        begin
        if [[ $cmd == apply ]]; then
            [[ -f ${2:-} ]] || die "用法  zf apply 新配置.json"
            "$binary" -config "$2" -wizard normalize >"$tmp/new.json"
        else
            "$binary" -wizard "$cmd" > "$tmp/new.json"
        fi
        "$binary" -check -config "$tmp/new.json"
        if cmp -s "$tmp/new.json" "$config"; then echo "配置未变更"; exit 0; fi
        snapshot "$config"
        put "$tmp/new.json" "$config" 0600
        if (( active )); then activate; else echo "服务已停止，使用 zf start 启动"; fi
        pending=0
        "$binary" -wizard list
        ;;
    start) begin; systemctl enable --now "$unit"; echo "已启动服务并开启自启" ;;
    stop) begin; systemctl disable --now "$unit"; echo "已停止服务并取消自启" ;;
    restart) begin; "$binary" -check; activate; echo "服务已重启" ;;
    uninstall)
        begin
        read -rp "卸载程序并保留 $config，输入 yes 确认 > " answer
        [[ $answer == yes ]] || die "已取消"
        systemctl disable --now "$unit"
        rm -f -- "$service_file" "$binary" "$manager"
        rmdir /usr/local/lib/tcpfwd 2>/dev/null || true
        systemctl daemon-reload
        echo "已卸载，保留 $config"
        ;;
    *) help_text; exit 2 ;;
esac
