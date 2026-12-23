package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	header := `{"sni":["*.example.org"],"rate":"80-100","period":30,"rules":[`
	first := `{"listen":"0.0.0.0:8443","target":"192.0.2.1:443"}`
	valid := header + first + `,{"listen":"[::]:8443","target":"[2001:db8::1]:443"}]}`
	load := func(s string) (config, error) {
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		return readConfig(path)
	}
	c, err := load(valid)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Rules) != 2 || c.low != 80 || c.high != 100 || !newPolicy(c).allow.matches("node.example.org") {
		t.Fatalf("global settings not parsed: %+v", c)
	}
	for _, mode := range []string{"each", "total"} {
		legacy, err := load(`{"mode":"` + mode + `",` + valid[1:])
		if err != nil || legacy.LegacyMode != "" || legacy.low != 80 || legacy.high != 100 {
			t.Errorf("legacy %s not migrated: %+v, %v", mode, legacy, err)
		}
	}
	for _, invalid := range []string{
		`{"mode":"unknown",` + valid[1:],
		valid + "{}",
		header + "]}",
		header + first + `,{"listen":"127.0.0.1:8443","target":"192.0.2.1:444"}]}`,
		header + first + `,{"listen":"[::1]:443","target":"127.0.0.1:8443"}]}`,
		header + `{"listen":"0.0.0.0:8443","target":"127.0.0.1:8443"}]}`,
		header + `{"listen":"127.0.0.1:0","target":"127.0.0.1:8443"}]}`,
		header + `{"listen":"127.0.0.1:444","target":"0.0.0.0:8443"}]}`,
		header + `{"listen":"127.0.0.1:444","target":"example.org:443"}]}`,
		header + `{"listen":"127.0.0.1:444","target":"127.0.0.1:8443","rate":"0"}]}`,
		`{"rate":"0","period":30,"mode":"each","rules":[` + first + "]}",
		`{"sni":null,"rate":"0","period":30,"mode":"each","rules":[` + first + "]}",
	} {
		if _, err := load(invalid); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}

func TestRates(t *testing.T) {
	for _, s := range []string{"", "0-10", "-1", "100-80", "80-", "1.5", "80-100-120", "100001", "10MB", "10 20"} {
		if _, _, err := parseRate(s); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
	for _, s := range []string{"0", "1", "80-100", "200", "100000"} {
		if _, _, err := parseRate(s); err != nil {
			t.Error(err)
		}
	}
}
