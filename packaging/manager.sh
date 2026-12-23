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
if [[ $cmd == menu ]]; then
    echo "TCP 转发管理  $("$binary" -version)"
    "$binary" -wizard list || true
    systemctl show "$unit" -p ActiveState -p StatusText --value || true
    cat <<'MENU'

  1  查看状态和当前限速       2  新增规则
  3  修改规则                 4  删除规则
  5  全局 SNI 白名单          6  全局限速
  7  最近日志                 8  重启服务
  9  启动服务并开机自启      10  停止服务并取消自启
 11  卸载并保留配置           0  退出
修改规则会重启服务，已有连接需要重连。
MENU
    read -rp "请选择 > " choice
    case "$choice" in
        1) cmd=status ;; 2) cmd=add ;; 3) cmd=edit ;; 4) cmd=delete ;;
        5) cmd=sni ;; 6) cmd=rate ;; 7) cmd=logs ;; 8) cmd=restart ;;
        9) cmd=start ;; 10) cmd=stop ;; 11) cmd=uninstall ;; 0) exit 0 ;; *) die "选项无效" ;;
    esac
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
            cp -- "$2" "$tmp/new.json"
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
    start) begin; systemctl enable --now "$unit" ;;
    stop) begin; systemctl disable --now "$unit" ;;
    restart) begin; "$binary" -check; activate ;;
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
