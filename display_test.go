package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestMenu(t *testing.T) {
	t.Setenv("ZF_STATE", "active")
	t.Setenv("ZF_ENABLED", "enabled")
	t.Setenv("ZF_STATUS", "全局 合计上限 94 Mbps / 0.0.0.0:8443 连接 2")
	cfg, err := readConfig("config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	ui := terminal{out: &b, width: 64}
	ui.menu(cfg)
	if !strings.Contains(b.String(), "20-30 秒随机切换") {
		t.Fatal("missing interval range")
	}
	for _, part := range []string{"运行中", "开机自启", "上传 + 下载", "94 Mbps", "所有端口共享", "含各级子域名", "8443", "192.0.2.10:443", "全局限速", "SNI 白名单", "退出菜单"} {
		if !strings.Contains(b.String(), part) {
			t.Errorf("missing %q", part)
		}
	}
	if strings.Contains(b.String(), "\033") || strings.Contains(b.String(), "0.0.0.0") {
		t.Fatal("noninteractive output should be clean and compact")
	}

	t.Setenv("ZF_STATE", "inactive")
	b.Reset()
	ui.width = 32
	ui.menu(cfg)
	if !strings.Contains(b.String(), "已停止") || strings.Contains(b.String(), "当前上限") || strings.Count(b.String(), "\n") < 24 {
		t.Errorf("expected a single column without stale rates:\n%s", b.String())
	}

	b.Reset()
	ui.color = true
	cfg.Period = switchPeriod{30, 30}
	ui.menu(cfg)
	if !strings.Contains(b.String(), "每 30 秒更新") {
		t.Fatal("missing fixed interval")
	}
	if !strings.Contains(b.String(), "\033[") {
		t.Fatal("missing terminal styles")
	}
}
