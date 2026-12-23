package main

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestAllowlist(t *testing.T) {
	a, err := parseAllowlist([]string{" SITE.example.org ", "*.edge.EXAMPLE.org", "xn--bcher-kva.example"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"site.example.org", "Node.edge.example.org", "XN--BCHER-KVA.example"} {
		if !a.matches(name) {
			t.Errorf("unexpected denial: %q", name)
		}
	}
	for _, name := range []string{"", "edge.example.org", "two.nodes.edge.example.org", "site.example.org.evil.com",
		"other.example.org", "site.example.org.", ".edge.example.org", "*.edge.example.org", "bad_1.edge.example.org",
		"-bad.edge.example.org", "©.edge.example.org", "a\x00.edge.example.org"} {
		if a.matches(name) {
			t.Errorf("unexpected match: %q", name)
		}
	}
	for _, domain := range []string{"", " ", "*", "*.com", "*.*.example.org", "*a.example.org", "abc..def", "a-.org",
		"127.0.0.1", "::1", "*.127.0.0.1", "a.org:443", "https://a.org", "a.org.", "猫.example.org",
		strings.Repeat("a", 64) + ".org", strings.Repeat("abc.", 63) + "org"} {
		if _, err := parseAllowlist([]string{"valid.example", domain}); err == nil {
			t.Errorf("accepted invalid rule: %q", domain)
		}
	}
}

func TestDomainBoundaries(t *testing.T) {
	for _, tc := range []struct {
		rule string
		yes  []string
		no   []string
	}{
		{"EXAMPLE.org",
			[]string{"example.org", "WWW.example.ORG", "a.b.c.example.org"},
			[]string{"org", "other.org", "notexample.org", "api.notexample.org", "example.org.evil", "a..example.org"}},
		{"api.example.org",
			[]string{"api.example.org", "a.b.API.example.org"},
			[]string{"example.org", "cdn.example.org", "testapi.example.org"}},
		{"*.Example.org",
			[]string{"WWW.example.org"},
			[]string{"example.org", "two.nodes.example.org", "x.example.org.evil"}},
		{"com",
			[]string{"COM"},
			[]string{"example.com", "sub.example.com", "net"}},
	} {
		a, err := parseAllowlist([]string{tc.rule})
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range tc.yes {
			if !a.matches(name) {
				t.Errorf("rule %q denied %q", tc.rule, name)
			}
		}
		for _, name := range tc.no {
			if a.matches(name) {
				t.Errorf("rule %q allowed %q", tc.rule, name)
			}
		}
	}
}

// Keep track of writes and deadlines without waiting for real network timeouts.
type helloTestConn struct {
	net.Conn
	input     io.Reader
	writes    bytes.Buffer
	deadlines []time.Time
}

func (c *helloTestConn) Read(p []byte) (int, error)  { return c.input.Read(p) }
func (c *helloTestConn) Write(p []byte) (int, error) { return c.writes.Write(p) }
func (c *helloTestConn) SetReadDeadline(d time.Time) error {
	c.deadlines = append(c.deadlines, d)
	return nil
}

func sampleHello(t *testing.T, name string) []byte {
	t.Helper()
	conn := &helloTestConn{input: bytes.NewReader(nil)}
	if err := tls.Client(conn, &tls.Config{ServerName: name}).Handshake(); err == nil {
		t.Fatal("unexpected handshake success with empty input")
	}
	wire := conn.writes.Bytes()
	if len(wire) < 5 || wire[0] != 22 {
		t.Fatal("expected TLS handshake record")
	}
	return wire[:5+int(binary.BigEndian.Uint16(wire[3:5]))]
}

func splitHello(record []byte, size int) []byte {
	body := record[5:]
	var wire []byte
	for len(body) > 0 {
		n := min(size, len(body))
		wire = append(wire, record[:3]...)
		wire = binary.BigEndian.AppendUint16(wire, uint16(n))
		wire = append(wire, body[:n]...)
		body = body[n:]
	}
	return wire
}

func TestInspect(t *testing.T) {
	a, err := parseAllowlist([]string{"*.example.org", "example.net"})
	if err != nil {
		t.Fatal(err)
	}
	hello := sampleHello(t, "One.EXAMPLE.org")
	for _, tc := range []struct {
		name string
		wire []byte
		pass bool
	}{
		{"exact wire", hello, true},
		{"read ahead", append(bytes.Clone(hello), []byte("more bytes")...), true},
		{"fragmented", splitHello(hello, 7), true},
		{"deep subdomain", splitHello(sampleHello(t, "One.Two.EXAMPLE.net"), 11), true},
		{"impostor", sampleHello(t, "one.notexample.net"), false},
		{"no SNI", sampleHello(t, "127.0.0.1"), false},
		{"wrong name", sampleHello(t, "other.org"), false},
		{"wrong depth", sampleHello(t, "a.b.example.org"), false},
		{"non TLS", []byte("GET / HTTP/1.1\r\n\r\n"), false},
		{"truncated", hello[:len(hello)-1], false},
		{"empty", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &helloTestConn{input: bytes.NewReader(tc.wire)}
			prefix, err := a.inspect(conn)
			if tc.pass != (err == nil) {
				t.Fatalf("pass=%v, inspect error=%v", tc.pass, err)
			}
			if tc.name == "no SNI" || tc.name == "wrong name" {
				if !errors.Is(err, errSNIRejected) {
					t.Errorf("unexpected error: %v", err)
				}
			}
			if tc.pass {
				rest, err := io.ReadAll(conn)
				if err != nil || !bytes.Equal(append(prefix, rest...), tc.wire) {
					t.Fatalf("wire data not preserved: %v", err)
				}
			}
			if conn.writes.Len() != 0 {
				t.Fatal("TLS alert leaked to client")
			}
			if len(conn.deadlines) != 2 || conn.deadlines[0].IsZero() || !conn.deadlines[1].IsZero() {
				t.Fatalf("unexpected deadline changes: %v", conn.deadlines)
			}
		})
	}
}

func TestInspectDisabled(t *testing.T) {
	a, err := parseAllowlist(nil)
	if err != nil {
		t.Fatal(err)
	}
	prefix, err := a.inspect(nil) // even reading a deadline here would panic
	if err != nil || len(prefix) != 0 {
		t.Errorf("unexpected result: %v %v", prefix, err)
	}
}

func TestInspectWireLimit(t *testing.T) {
	a, err := parseAllowlist([]string{"site.example.org"})
	if err != nil {
		t.Fatal(err)
	}
	// A 60,000-byte handshake split into many tiny TLS records.
	record := append([]byte{22, 3, 1, 0, 0, 1, 0, 0xea, 0x60}, make([]byte, 60000)...)
	wire := splitHello(record, 2)
	reader := bytes.NewReader(wire)
	if _, err := a.inspect(&helloTestConn{input: reader}); err == nil {
		t.Fatal("accepted oversized input")
	}
	if n := len(wire) - reader.Len(); n > 128<<10 {
		t.Fatalf("wire limit exceeded, consumed %d bytes", n)
	}
}
