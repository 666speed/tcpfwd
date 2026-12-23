package main

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

type allowlist map[string]struct{}

func validDNSName(name string) bool {
	// Reject IP literals, including dotted decimal with leading zeroes.
	if len(name) == 0 || len(name) > 253 || strings.Trim(name, "0123456789.") == "" {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func parseAllowlist(domains []string) (allowlist, error) {
	a := make(allowlist, len(domains))
	for _, domain := range domains {
		domain = strings.TrimSpace(domain)
		base, wildcard := strings.CutPrefix(domain, "*.")
		if !validDNSName(base) || len(domain) > 253 || (wildcard && !strings.Contains(base, ".")) {
			return nil, fmt.Errorf("SNI 白名单域名无效 %q", domain)
		}
		a[strings.ToLower(domain)] = struct{}{}
	}
	return a, nil
}

func (a allowlist) matches(name string) bool {
	if !validDNSName(name) {
		return false
	}
	name = strings.ToLower(name)
	if _, ok := a[name]; ok {
		return true
	}
	// Only explicit wildcards are restricted to exactly one extra label.
	_, suffix, _ := strings.Cut(name, ".")
	if _, ok := a["*."+suffix]; ok {
		return true
	}
	// Check complete parent domains, stopping before a single label so a
	// rule such as "com" never grants access to every name under .com.
	for strings.Contains(suffix, ".") {
		if _, ok := a[suffix]; ok {
			return true
		}
		_, suffix, _ = strings.Cut(suffix, ".")
	}
	return false
}

// crypto/tls may write alerts when inspection stops. Never send them to the
// client, since the actual TLS handshake is between client and upstream.
type helloConn struct {
	net.Conn
	input io.Reader
}

func (c helloConn) Read(p []byte) (int, error)  { return c.input.Read(p) }
func (c helloConn) Write(p []byte) (int, error) { return len(p), nil }

var (
	errSNIRejected    = errors.New("SNI 缺失或不在白名单中")
	errHelloInspected = errors.New("ClientHello inspected")
)

// inspect returns every byte read, including any data following ClientHello
// that the TLS parser read ahead. Replay this prefix once before forwarding.
func (a allowlist) inspect(conn net.Conn) ([]byte, error) {
	if len(a) == 0 {
		return nil, nil
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return nil, err
	}
	var prefix bytes.Buffer
	input := io.TeeReader(io.LimitReader(conn, 128<<10), &prefix)
	probe := tls.Server(helloConn{conn, input}, &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if !a.matches(hello.ServerName) {
				return nil, errSNIRejected
			}
			return nil, errHelloInspected
		},
	})
	err := probe.Handshake()
	if resetErr := conn.SetReadDeadline(time.Time{}); resetErr != nil {
		return nil, resetErr
	}
	if !errors.Is(err, errHelloInspected) {
		if errors.Is(err, errSNIRejected) {
			return nil, errSNIRejected
		}
		return nil, errors.New("未收到完整有效的 TLS ClientHello")
	}
	return prefix.Bytes(), nil
}
