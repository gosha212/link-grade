package config

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecodeDefaults(t *testing.T) {
	c, err := Decode(strings.NewReader("measurements:\n  icmp:\n    timeout: 1500ms\nfeatures:\n  speed: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Measurements.ICMP != (Timing{2 * time.Second, 1500 * time.Millisecond}) ||
		c.Features.Speed || !c.Features.Host || len(c.Targets) != 8 ||
		c.Speed.Provider != "ookla" || c.Speed.Interval != time.Hour || c.Speed.RunOnStart || c.WantsOokla() {
		t.Fatalf("default and override mix is wrong: %+v", c)
	}
	if _, err := Load("../../config/linkgrade.yaml"); err != nil {
		t.Fatal(err)
	}
	empty, err := Decode(strings.NewReader("targets: []\n"))
	if err != nil || len(empty.Targets) != 0 {
		t.Fatalf("explicit empty list must replace defaults, got %v, %v", empty.Targets, err)
	}
	_, err = Decode(strings.NewReader("targets: [{name: srv, type: dns, address: '192.0.2.1', query_name: _sip._tcp.example.com., query_type: SRV}]"))
	if err != nil {
		t.Fatalf("valid SRV name rejected: %v", err)
	}
}

func TestOoklaSetupSelection(t *testing.T) {
	c := Defaults()
	for _, tc := range []struct {
		provider     string
		enabled, opt bool
		want         bool
	}{
		{"auto", true, false, false},
		{"auto", true, true, true},
		{"ookla", true, false, false},
		{"ookla", true, true, true},
		{"ookla", false, true, false},
		{"librespeed", true, true, false},
		{"mock", true, true, false},
	} {
		c.Speed.Provider, c.Features.Speed, c.Speed.Ookla.AcceptTerms = tc.provider, tc.enabled, tc.opt
		if got := c.WantsOokla(); got != tc.want {
			t.Errorf("WantsOokla(%+v) = %t", tc, got)
		}
	}
}

func TestOoklaConsentEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "linkgrade.yaml")
	for _, tc := range []struct {
		name, env, yaml string
		want, invalid   bool
	}{
		{"empty uses YAML", "", "true", true, false},
		{"true overrides YAML", "true", "false", true, false},
		{"false overrides YAML", "false", "true", false, false},
		{"invalid value", "yes", "false", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LINKGRADE_OOKLA_ACCEPT_TERMS", tc.env)
			if err := os.WriteFile(path, []byte("speed: {ookla: {accept_terms: "+tc.yaml+"}}"), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := Load(path)
			if (err != nil) != tc.invalid || c.Speed.Ookla.AcceptTerms != tc.want {
				t.Fatalf("accept_terms = %t, error = %v", c.Speed.Ookla.AcceptTerms, err)
			}
		})
	}
}

func TestInvalidConfig(t *testing.T) {
	cases := []struct{ input, want string }{
		{"storage: {retension: 4d}", "field retension not found"},
		{"storage: {retention: 4d, retention: 8d}", "already set"},
		{"---\n{}\n---\n{}", "one YAML document"},
		{"measurements: {icmp: {timeout: 2s}}", "measurements.icmp"},
		{"measurements: {icmp: {timeout: 1us}}", "measurements.icmp"},
		{"speed: {interval: 1m}", "speed requires"},
		{"speed: {provider: unknown}", "speed.provider"},
		{"speed: {server_id: -1}", "speed.server_id"},
		{"speed: {server_list_file: /config/../other}", "speed.server_list_file"},
		{"isp: {expected_download_mbps: .nan}", "ISP expected"},
		{"storage: {retention: 100000000y}", "storage.retention"},
		{"storage: {max_size: 4XB}", "storage.max_size"},
		{"logging: {level: verbose}", "logging.level"},
		{"gateway: {address: 127.0.0.1}", "gateway.address"},
		{"targets: [{name: gateway, type: icmp, address: 1.1.1.1}]", "reserved"},
		{"targets: [{name: main, type: https, address: 'http://example.com'}]", "https URL"},
		{"targets: [{name: main, type: tcp, address: 'example.com:99999'}]", "host:port"},
		{"targets: [{name: main, type: dns, address: '2001:db8::1'}]", "query_name"},
		{"targets: [{name: main, type: dns, address: 1.1.1.1, query_name: example.com, query_type: BAD}]", "query_type"},
		{"targets: [{name: main, type: tcp, address: 'host:53', query_name: ignored}]", "only supported for DNS"},
		{"targets: [{name: a, type: http, address: 'http://foo/', internet: true}, {name: b, type: https, address: 'https://Foo./', internet: true}]", "already counted"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			_, err := Decode(strings.NewReader(tc.input))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Decode(%q) = %v, want %q", tc.input, err, tc.want)
			}
		})
	}
}

func TestDefaultGateway(t *testing.T) {
	routes := `Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT
docker0 00000000 010011AC 0003 0 0 0 00000000 0 0 0
eth0    00000000 0114A8C0 0003 0 0 50 00000000 0 0 0
wlan0   00000000 0101A8C0 0003 0 0 600 00000000 0 0 0
tun0    00000000 00000000 0001 0 0 0 00000000 0 0 0
`
	addr, err := defaultGateway(strings.NewReader(routes))
	if err != nil || addr != "192.168.20.1" {
		t.Fatalf("defaultGateway = %q, %v", addr, err)
	}
	if _, err := defaultGateway(strings.NewReader("no routes")); err == nil {
		t.Fatal("expected route discovery to fail without a gateway")
	}
}

func TestRenderFlagsAndPasswordPersistence(t *testing.T) {
	c := Defaults()
	c.Features.Network, c.Features.Host = false, false
	c.Gateway.Address = "192.168.1.1"
	out, secrets := t.TempDir(), t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := c.Render(out, "/nonexistent", secrets, log); err != nil {
		t.Fatal(err)
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	prom := read(filepath.Join(out, "prometheus.yaml"))
	if !strings.Contains(prom, "192.168.1.1") || strings.Contains(prom, "cloudflare") ||
		strings.Contains(prom, "node:9100") || strings.Contains(prom, "host-metrics") {
		t.Fatalf("wrong scrape jobs: %s", prom)
	}
	path := filepath.Join(secrets, "admin-password")
	password := read(path)
	if len(password) != 48 {
		t.Fatal("unexpected password length")
	}
	c.Features.Gateway = false
	if err := c.Render(out, "/nonexistent", secrets, log); err != nil {
		t.Fatal(err)
	}
	if read(path) != password || strings.Contains(read(filepath.Join(out, "prometheus.yaml")), "192.168.1.1") {
		t.Fatal("render failed to preserve password or remove disabled gateway")
	}
}
