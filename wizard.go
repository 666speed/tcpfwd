package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

func showRules(c config) {
	names := strings.Join(c.SNI, ", ")
	if len(c.SNI) == 0 {
		names = "关闭，允许所有 TCP"
	}
	mode := "上下行分别"
	if c.Mode == "total" {
		mode = "上下行合计"
	}
	speed := "不限速"
	if c.low > 0 {
		speed = fmt.Sprintf("%s %s Mbps", mode, c.Rate)
		if c.low != c.high {
			speed += fmt.Sprintf("  间隔 %ds", c.Period)
		}
	}
	fmt.Fprintf(os.Stderr, "全局限速  %s\n全局 SNI  %s\n", speed, names)
	for i, r := range c.Rules {
		fmt.Fprintf(os.Stderr, "%d) %s → %s\n", i+1, r.Listen, r.Target)
	}
}

func commaList(s string) []string {
	items := strings.Split(strings.ReplaceAll(s, "，", ","), ",")
	for i := range items {
		items[i] = strings.TrimSpace(items[i])
	}
	return items
}

// Keep prompts on stderr. The caller installs stdout only after validation.
func wizard(c config, action string) error {
	if action == "init" {
		c = config{Rate: "80-100", Period: 30, Mode: "each"}
	} else {
		showRules(c)
	}
	if action == "list" {
		return nil
	}
	scanner := bufio.NewScanner(os.Stdin)
	var inputErr error
	ask := func(label, fallback string) string {
		if inputErr != nil {
			return ""
		}
		fmt.Fprint(os.Stderr, label)
		if fallback != "" {
			fmt.Fprintf(os.Stderr, " [%s]", fallback)
		}
		fmt.Fprint(os.Stderr, " > ")
		if !scanner.Scan() {
			inputErr = errors.New("输入结束，已取消")
			return ""
		}
		if answer := strings.TrimSpace(scanner.Text()); answer != "" {
			return answer
		}
		return fallback
	}
	i := len(c.Rules)
	if action == "edit" || action == "delete" {
		n, err := strconv.Atoi(ask("规则编号", ""))
		if err != nil || n < 1 || n > len(c.Rules) {
			return errors.New("规则编号无效")
		}
		i = n - 1
	}
	switch action {
	case "delete":
		if len(c.Rules) == 1 {
			return errors.New("这是最后一条规则，请编辑规则或执行 zf stop 停用服务")
		}
		if ask("输入 yes 确认删除", "") != "yes" {
			return errors.New("已取消")
		}
		c.Rules = append(c.Rules[:i], c.Rules[i+1:]...)
	case "init", "add", "edit":
		bind, port, target, destPort := "0.0.0.0", "8443", "", "443"
		if action == "edit" {
			bind, port, _ = net.SplitHostPort(c.Rules[i].Listen)
			target, destPort, _ = net.SplitHostPort(c.Rules[i].Target)
		}
		fmt.Fprintln(os.Stderr, "配置 TCP 转发（回车使用方括号内的默认值）")
		bind = ask("监听 IP，0.0.0.0 表示全部 IPv4 接口", bind)
		ports := commaList(ask("监听端口，可用逗号分隔多个端口", port))
		target = ask("目标 IP", target)
		dests := commaList(ask("目标端口，可填一个或按监听顺序一一对应", destPort))
		if len(dests) != 1 && len(dests) != len(ports) {
			return errors.New("目标端口数量与监听端口数量不匹配")
		}
		for j, src := range ports {
			r := rule{Listen: net.JoinHostPort(bind, src), Target: net.JoinHostPort(target, dests[j%len(dests)])}
			if action == "edit" && j == 0 {
				c.Rules[i] = r
			} else {
				c.Rules = append(c.Rules, r)
			}
		}
	case "sni", "rate":
	default:
		return fmt.Errorf("未知操作 %q", action)
	}
	if action == "init" || action == "sni" {
		names := strings.Join(c.SNI, ",")
		if action != "init" && names == "" {
			names = "-"
		}
		names = ask("全局 TLS SNI 白名单，多个域名用逗号分隔，输入 - 关闭过滤", names)
		if names == "-" {
			c.SNI = []string{}
		} else {
			c.SNI = commaList(names)
		}
	}
	if action == "init" || action == "rate" {
		c.Rate = ask("全局限速 Mbps，区间如 80-100，固定如 90，输入 0 不限速", c.Rate)
		if strings.Contains(c.Rate, "-") {
			c.Period, _ = strconv.Atoi(ask("各方向切换间隔（秒）", strconv.Itoa(c.Period)))
		}
		if c.Rate != "0" {
			c.Mode = ask("each 上下行分别限速，total 上下行共享总上限", c.Mode)
		}
	}
	if inputErr != nil {
		return inputErr
	}
	if err := c.validate(); err != nil {
		return err
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	return out.Encode(c)
}
