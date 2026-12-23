package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
)

// All interactive output goes to stderr. stdout is reserved for JSON.
type terminal struct {
	out   io.Writer
	width int
	color bool
}

func console() terminal {
	cols, _ := strconv.Atoi(os.Getenv("ZF_COLUMNS"))
	if cols < 1 {
		cols = 68
	}
	info, err := os.Stderr.Stat()
	_, plain := os.LookupEnv("NO_COLOR")
	term := os.Getenv("TERM")
	color := err == nil && info.Mode()&os.ModeCharDevice != 0 && !plain && term != "" && term != "dumb"
	return terminal{os.Stderr, max(26, min(cols-4, 64)), color}
}

const (
	accent = "1;38;5;80"
	good   = "1;38;5;78"
	warn   = "38;5;215"
	muted  = "38;5;246"
	bold   = "1"
	tag    = "1;38;5;17;48;5;80"
)

func (t terminal) paint(code, s string) string {
	if !t.color {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

func (t terminal) line(format string, args ...any) {
	fmt.Fprintf(t.out, "  "+format+"\n", args...)
}

func (t terminal) divider() {
	t.line("%s", t.paint(muted, strings.Repeat("─", t.width)))
}

func (t terminal) section(label string) {
	fmt.Fprintln(t.out)
	t.line("%s  %s", t.paint(accent, "▎"), t.paint(bold, label))
}

func (t terminal) header(state, enabled string) {
	title := t.paint(tag, " ZF ") + "  " + t.paint(bold, "TCP 转发") + "  " + t.paint(muted, version)
	if state == "" {
		t.line("%s", title)
		return
	}
	status := t.paint(warn, "● 未启动")
	switch state {
	case "active":
		status = t.paint(good, "● 运行中")
	case "failed":
		status = t.paint(warn, "● 启动失败")
	case "activating":
		status = t.paint(warn, "● 启动中")
	case "inactive":
		status = t.paint(muted, "○ 已停止")
	}
	switch enabled {
	case "enabled":
		status += "  " + t.paint(muted, "开机自启")
	case "disabled":
		status += "  " + t.paint(muted, "未设自启")
	}
	if t.width < 48 {
		t.line("%s", title)
		t.line("%s", status)
	} else {
		t.line("%s%s%s", title, strings.Repeat(" ", max(2, t.width-34-len(version))), status)
	}
}

func (t terminal) summary(c config, compact bool) {
	speed := "不限速"
	if c.low > 0 {
		mode := "双向独立"
		if c.Mode == "total" {
			mode = "上下行合计"
		}
		speed = t.paint(bold, c.Rate+" Mbps") + "  " + mode
		if c.low != c.high && t.width >= 46 {
			speed += "  " + t.paint(muted, fmt.Sprintf("每 %d 秒更新", c.Period))
		}
	}
	t.line("%s  %s", t.paint(muted, "全局限速"), speed)
	if c.low != c.high && t.width < 46 {
		t.line("%s  每 %d 秒更新", t.paint(muted, "切换间隔"), c.Period)
	}
	if compact && os.Getenv("ZF_STATE") == "active" && c.low > 0 {
		first, _, _ := strings.Cut(os.Getenv("ZF_STATUS"), " / ")
		if rates, ok := strings.CutPrefix(first, "全局 上限 "); ok {
			up, down, _ := strings.Cut(rates, " ")
			t.line("%s  %s   %s", t.paint(muted, "当前上限"), t.paint(accent, up+" Mbps"), t.paint(good, down))
		} else if total, ok := strings.CutPrefix(first, "全局 合计上限 "); ok {
			t.line("%s  %s", t.paint(muted, "当前上限"), t.paint(accent, total))
		}
	}
	names := strings.Join(c.SNI, ", ")
	if names == "" {
		names = "关闭  " + t.paint(muted, "允许普通 TCP")
	} else if compact && len(names) > t.width-10 {
		names = fmt.Sprintf("%d 条  ·  zf list", len(c.SNI))
	} else if len(names)+24 <= t.width && len(c.SNI) == 1 && !strings.HasPrefix(names, "*.") && strings.Contains(names, ".") {
		names += "  " + t.paint(muted, "含各级子域名")
	}
	t.line("%s  %s", t.paint(muted, "全局 SNI"), names)
	t.divider()
	n := len(c.Rules)
	t.line("%s  %s", t.paint(bold, "端口映射"), t.paint(muted, fmt.Sprintf("共 %d 条", n)))
	for i, r := range c.Rules {
		if compact && i == 4 && n > 5 {
			t.line("%s", t.paint(muted, fmt.Sprintf("     还有 %d 条，输入 zf list 查看全部", n-i)))
			break
		}
		src := r.Listen
		if host, port, _ := net.SplitHostPort(src); host == "0.0.0.0" {
			src = port
		}
		t.line("%s  %s  %s  %s", t.paint(muted, fmt.Sprintf("%02d", i+1)), t.paint(accent, fmt.Sprintf("%-5s", src)), t.paint(muted, "→"), r.Target)
	}
}

func (t terminal) menu(c config) {
	t.header(os.Getenv("ZF_STATE"), os.Getenv("ZF_ENABLED"))
	t.divider()
	t.summary(c, true)
	t.divider()
	items := []string{"退出菜单", "状态与统计", "新增转发", "修改转发", "删除转发", "SNI 白名单", "全局限速", "查看日志", "重启服务", "启动并自启", "停止并取消自启", "卸载程序"}
	button := func(i int) string {
		key := t.paint(accent, fmt.Sprintf("%2d", i))
		label := items[i]
		if i == 11 {
			label = t.paint(warn, label)
		}
		return key + "  " + label
	}
	if t.width < 42 {
		t.line("%s", t.paint(bold, "转发与策略"))
		for i := 1; i <= 12; i++ {
			if i == 7 {
				t.line("%s", t.paint(bold, "服务管理"))
			}
			t.line("%s", button(i%12))
		}
	} else {
		// Each left label spans eight or ten terminal cells.
		col := t.width / 2
		t.line("%s%s%s", t.paint(bold, "转发与策略"), strings.Repeat(" ", col-10), t.paint(bold, "服务管理"))
		for i := 1; i <= 6; i++ {
			left := 12
			if i == 1 || i == 5 {
				left = 14
			}
			t.line("%s%s%s", button(i), strings.Repeat(" ", col-left), button((i+6)%12))
		}
	}
	t.divider()
	t.line("%s", t.paint(muted, "修改配置后现有连接需重连"))
	fmt.Fprintf(t.out, "  %s  %s  %s ", t.paint(bold, "选择编号"), t.paint(muted, "回车刷新 · 0 退出"), t.paint(accent, "›"))
}
