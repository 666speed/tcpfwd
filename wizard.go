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

func commaList(s string) []string {
	items := strings.Split(strings.ReplaceAll(s, "，", ","), ",")
	for i := range items {
		items[i] = strings.TrimSpace(items[i])
	}
	return items
}

// Keep prompts on stderr. The caller installs stdout only after validation.
func wizard(c config, action string) error {
	ui := console()
	if action == "menu" {
		ui.menu(c)
		return nil
	}
	if action == "normalize" {
		return writeConfig(c)
	}
	if action == "init" {
		c = config{Rate: "80-100", Period: switchPeriod{30, 30}}
		ui.header("", "")
		ui.divider()
		ui.line("%s", ui.paint(muted, "回车使用默认值，多个端口用逗号分隔"))
	} else if action != "sni" && action != "rate" {
		ui.summary(c, false)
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
		fmt.Fprintf(os.Stderr, "  %s", ui.paint(bold, label))
		if fallback != "" {
			fmt.Fprintf(os.Stderr, " %s", ui.paint(muted, "["+fallback+"]"))
		}
		fmt.Fprintf(os.Stderr, " %s ", ui.paint(accent, "›"))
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
		ui.divider()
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
		ui.section("端口转发")
		if action != "init" {
			ui.line("%s", ui.paint(muted, "多个端口用逗号分隔，回车保留默认值"))
		}
		ports := commaList(ask("监听端口", port))
		target = ask("目标 IP", target)
		if len(ports) > 1 {
			ui.line("%s", ui.paint(muted, "目标端口可填一个，也可按监听顺序一一对应"))
		}
		dests := commaList(ask("目标端口", destPort))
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
		ui.section("全局 SNI 白名单")
		ui.line("%s", ui.paint(muted, "填 example.com 即包含主域名及各级子域名"))
		ui.line("%s", ui.paint(muted, "多个域名用逗号分隔，输入 - 关闭过滤"))
		names = ask("主域名", names)
		if names == "-" {
			c.SNI = []string{}
		} else {
			c.SNI = commaList(names)
		}
	}
	if action == "init" || action == "rate" {
		ui.section("全局限速")
		ui.line("%s", ui.paint(muted, "所有端口共享，按客户端上传和下载合计"))
		ui.line("%s", ui.paint(muted, "同一份数据只计一次，单网卡带宽无需翻倍"))
		ui.line("%s", ui.paint(muted, "区间填 80-100，固定填 90，输入 0 不限速"))
		c.Rate = ask("速率 Mbps", c.Rate)
		if inputErr != nil {
			return inputErr
		}
		low, high, err := parseRate(c.Rate)
		if err != nil {
			return err
		}
		if low != high {
			ui.line("%s", ui.paint(muted, "填 20-30 每次随机等待 20 至 30 秒，填 30 固定间隔"))
			answer := ask("切换间隔（秒）", c.Period.String())
			if inputErr != nil {
				return inputErr
			}
			c.Period, err = parsePeriod(answer)
			if err != nil {
				return err
			}
		}
	}
	if inputErr != nil {
		return inputErr
	}
	if err := c.validate(); err != nil {
		return err
	}
	return writeConfig(c)
}

func writeConfig(c config) error {
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	return out.Encode(c)
}
