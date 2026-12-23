package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

type config struct {
	SNI        []string     `json:"sni"`
	Rate       string       `json:"rate"`
	Period     switchPeriod `json:"period"`
	LegacyMode string       `json:"mode,omitempty"`
	Rules      []rule       `json:"rules"`

	allow     allowlist
	low, high int
}

type rule struct {
	Listen string `json:"listen"`
	Target string `json:"target"`
}

// Times are whole seconds. Fixed values keep the numeric JSON format used by v1.2.
type switchPeriod struct{ min, max int }

func parsePeriod(s string) (switchPeriod, error) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "秒"))
	left, right, ranged := strings.Cut(s, "-")
	if !ranged {
		right = left
	}
	lo, err1 := strconv.ParseUint(strings.TrimSpace(left), 10, 32)
	hi, err2 := strconv.ParseUint(strings.TrimSpace(right), 10, 32)
	if err1 != nil || err2 != nil || lo < 1 || hi < lo || hi > 86400 {
		return switchPeriod{}, fmt.Errorf("切换间隔 %q 无效，请填 1–86400 秒内的整数或区间，如 30 或 20-30", s)
	}
	return switchPeriod{int(lo), int(hi)}, nil
}

func (p switchPeriod) String() string {
	if p.min == p.max {
		return strconv.Itoa(p.min)
	}
	return fmt.Sprintf("%d-%d", p.min, p.max)
}

func (p switchPeriod) MarshalJSON() ([]byte, error) {
	if p.min == p.max {
		return json.Marshal(p.min)
	}
	return json.Marshal(p.String())
}

func (p *switchPeriod) UnmarshalJSON(data []byte) error {
	s := string(data)
	if len(data) > 0 && data[0] == '"' {
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
	}
	value, err := parsePeriod(s)
	if err == nil {
		*p = value
	}
	return err
}

func parseRate(s string) (int, int, error) {
	if s == "0" {
		return 0, 0, nil
	}
	a, b, found := strings.Cut(s, "-")
	if !found {
		b = a
	}
	lo, err1 := strconv.ParseUint(a, 10, 32)
	hi, err2 := strconv.ParseUint(b, 10, 32)
	if err1 != nil || err2 != nil || lo < 1 || hi < lo || hi > 100000 {
		return 0, 0, fmt.Errorf("限速 %q 无效，请填 1–100000 内的整数或区间，如 90 或 80-100，0 表示不限速", s)
	}
	return int(lo), int(hi), nil
}

func endpoint(s string, listen bool) (netip.AddrPort, error) {
	addr, err := netip.ParseAddrPort(s)
	ip := addr.Addr()
	if err != nil || addr.Port() == 0 || ip.Is4In6() || ip.Zone() != "" || ip.IsMulticast() ||
		(!listen && ip.IsUnspecified()) || ip.String() == "255.255.255.255" {
		return netip.AddrPort{}, fmt.Errorf("地址 %q 无效，请用 IP:端口 或 [IPv6]:端口，端口范围 1–65535", s)
	}
	return addr, nil
}

func (r *rule) validate() error {
	listen, err := endpoint(r.Listen, true)
	if err != nil {
		return fmt.Errorf("监听%w", err)
	}
	target, err := endpoint(r.Target, false)
	if err != nil {
		return fmt.Errorf("目标%w", err)
	}
	r.Listen, r.Target = listen.String(), target.String()
	return nil
}

func (c *config) validate() error {
	if c.SNI == nil {
		return errors.New("请明确设置 sni，纯 TCP 使用空数组 []")
	}
	var err error
	if c.allow, err = parseAllowlist(c.SNI); err != nil {
		return err
	}
	if c.low, c.high, err = parseRate(c.Rate); err != nil {
		return err
	}
	if c.Period.min == 0 {
		return errors.New("请设置切换间隔 period，例如 30 或 \"20-30\"")
	}
	// Read both v1.0/v1.1 variants. All traffic now shares a single budget.
	if c.LegacyMode != "" && c.LegacyMode != "each" && c.LegacyMode != "total" {
		return errors.New("旧版限速模式无效，请删除 mode 字段")
	}
	c.LegacyMode = ""
	if len(c.Rules) == 0 {
		return errors.New("至少需要一条转发规则")
	}
	local := make(map[netip.Addr]bool)
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return fmt.Errorf("读取本机地址失败: %w", err)
	}
	for _, addr := range addrs {
		if prefix, err := netip.ParsePrefix(addr.String()); err == nil {
			local[prefix.Addr().Unmap()] = true
		}
	}
	var listeners []netip.AddrPort
	for i := range c.Rules {
		r := &c.Rules[i]
		if err := r.validate(); err != nil {
			return fmt.Errorf("规则 %d: %w", i+1, err)
		}
		addr := netip.MustParseAddrPort(r.Listen)
		for _, other := range listeners {
			if addr.Port() == other.Port() && addr.Addr().Is4() == other.Addr().Is4() &&
				(addr == other || addr.Addr().IsUnspecified() || other.Addr().IsUnspecified()) {
				return fmt.Errorf("监听地址冲突 %s 与 %s", addr, other)
			}
		}
		listeners = append(listeners, addr)
	}
	// Local forwarding chains could create cycles, including indirect ones.
	for _, r := range c.Rules {
		dst := netip.MustParseAddrPort(r.Target)
		for _, src := range listeners {
			if dst == src || (dst.Port() == src.Port() && dst.Addr().Is4() == src.Addr().Is4() &&
				src.Addr().IsUnspecified() && (local[dst.Addr()] || dst.Addr().IsLoopback())) {
				return fmt.Errorf("目标 %s 指向本机转发监听 %s，请检查转发环路", dst, src)
			}
		}
	}
	return nil
}

func readConfig(path string) (config, error) {
	var c config
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	if d.Decode(new(any)) != io.EOF {
		return c, errors.New("JSON 配置末尾有多余内容")
	}
	return c, c.validate()
}
