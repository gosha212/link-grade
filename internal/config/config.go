package config

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v2"
)

type Timing struct {
	Interval time.Duration `yaml:"interval"`
	Timeout  time.Duration `yaml:"timeout"`
}

type Target struct {
	Name      string `yaml:"name"`
	Type      string `yaml:"type"`
	Address   string `yaml:"address"`
	Internet  bool   `yaml:"internet"`
	QueryName string `yaml:"query_name,omitempty"`
	QueryType string `yaml:"query_type,omitempty"`
}

type Config struct {
	ISP struct {
		Download float64 `yaml:"expected_download_mbps"`
		Upload   float64 `yaml:"expected_upload_mbps"`
	} `yaml:"isp"`
	Features struct {
		Gateway bool
		Network bool
		Host    bool
		Speed   bool
	}
	Gateway      struct{ Address string }
	Measurements struct {
		ICMP Timing
		DNS  Timing
		HTTP Timing
		TCP  Timing
		Host Timing
	}
	Speed struct {
		Provider       string
		Interval       time.Duration
		Timeout        time.Duration
		RunOnStart     bool   `yaml:"run_on_start"`
		ServerID       int    `yaml:"server_id"`
		ServerListURL  string `yaml:"server_list_url"`
		ServerListFile string `yaml:"server_list_file"`
		Ookla          struct {
			AcceptTerms bool `yaml:"accept_terms"`
		}
	}
	Storage struct {
		Retention string
		MaxSize   string `yaml:"max_size"`
	}
	Logging struct {
		Level  string
		Format string
	}
	Targets []Target
}

func Defaults() Config {
	var c Config
	c.Features.Gateway, c.Features.Network, c.Features.Host, c.Features.Speed = true, true, true, true
	c.Gateway.Address = "auto"
	c.Measurements.ICMP = Timing{2 * time.Second, time.Second}
	c.Measurements.DNS = Timing{30 * time.Second, 5 * time.Second}
	c.Measurements.HTTP, c.Measurements.TCP = c.Measurements.DNS, c.Measurements.DNS
	c.Measurements.Host = Timing{15 * time.Second, 5 * time.Second}
	c.Speed.Provider, c.Speed.Interval, c.Speed.Timeout = "ookla", time.Hour, 2*time.Minute
	c.Storage.Retention, c.Storage.MaxSize = "30d", "4GB"
	c.Logging.Level, c.Logging.Format = "info", "json"
	c.Targets = []Target{
		{Name: "cloudflare", Type: "icmp", Address: "1.1.1.1", Internet: true},
		{Name: "google", Type: "icmp", Address: "8.8.8.8", Internet: true},
		{Name: "quad9", Type: "icmp", Address: "9.9.9.9", Internet: true},
		{Name: "cloudflare-dns", Type: "dns", Address: "1.1.1.1:53", QueryName: "example.com.", QueryType: "A"},
		{Name: "google-dns", Type: "dns", Address: "8.8.8.8:53", QueryName: "example.com.", QueryType: "A"},
		{Name: "quad9-dns", Type: "dns", Address: "9.9.9.9:53", QueryName: "example.com.", QueryType: "A"},
		{Name: "google-https", Type: "https", Address: "https://www.google.com/", Internet: true},
		{Name: "github-https", Type: "https", Address: "https://github.com/", Internet: true},
	}
	return c
}

func Load(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer file.Close()
	c, err := Decode(file)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	switch value := os.Getenv("LINKGRADE_OOKLA_ACCEPT_TERMS"); value {
	case "":
	case "true", "false":
		c.Speed.Ookla.AcceptTerms = value == "true"
	default:
		return Config{}, errors.New("LINKGRADE_OOKLA_ACCEPT_TERMS must be true or false")
	}
	return c, nil
}

func Decode(r io.Reader) (Config, error) {
	c := Defaults()
	decoder := yaml.NewDecoder(r)
	decoder.SetStrict(true)
	if err := decoder.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("expected exactly one YAML document")
	}
	return c, c.validate()
}

var (
	targetName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	hostName   = regexp.MustCompile(`(?i)^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	dnsLabel   = regexp.MustCompile(`(?i)^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)
	retention  = regexp.MustCompile(`^([1-9][0-9]*)(h|d|w|y)$`)
	sizeLimit  = regexp.MustCompile(`^([1-9][0-9]*)(MB|GB|TB)$`)
)

func (c Config) validate() error {
	for _, rate := range []float64{c.ISP.Download, c.ISP.Upload} {
		if rate < 0 || math.IsNaN(rate) || math.IsInf(rate*1e6, 0) {
			return errors.New("ISP expected rates must be finite nonnegative Mbps")
		}
	}
	gateway := net.ParseIP(c.Gateway.Address)
	if c.Gateway.Address != "auto" && (gateway == nil || !gateway.IsGlobalUnicast()) {
		return errors.New("gateway.address must be auto or a unicast router IP")
	}
	for name, timing := range map[string]Timing{
		"icmp": c.Measurements.ICMP, "dns": c.Measurements.DNS, "http": c.Measurements.HTTP,
		"tcp": c.Measurements.TCP, "host": c.Measurements.Host,
	} {
		if timing.Timeout < time.Millisecond || timing.Interval <= timing.Timeout ||
			timing.Timeout%time.Millisecond != 0 || timing.Interval%time.Millisecond != 0 {
			return fmt.Errorf("measurements.%s requires 1ms <= timeout < interval with whole milliseconds", name)
		}
	}
	switch c.Speed.Provider {
	case "auto", "ookla", "librespeed", "mock":
	default:
		return errors.New("speed.provider must be auto, ookla, librespeed or mock")
	}
	if c.Speed.Timeout < time.Second || c.Speed.Interval <= c.Speed.Timeout {
		return errors.New("speed requires 1s <= timeout < interval")
	}
	if c.Speed.ServerID < 0 {
		return errors.New("speed.server_id must be 0 (automatic) or a positive ID")
	}
	if c.Speed.ServerListURL != "" && (!validURL(c.Speed.ServerListURL, "") || c.Speed.ServerListFile != "") {
		return errors.New("speed.server_list_url must be an HTTP(S) URL and cannot be combined with server_list_file")
	}
	if c.Speed.ServerListFile != "" && (!strings.HasPrefix(c.Speed.ServerListFile, "/config/") ||
		filepath.Clean(c.Speed.ServerListFile) != c.Speed.ServerListFile) {
		return errors.New("speed.server_list_file must be a file inside /config")
	}
	if c.Speed.Provider == "ookla" && (c.Speed.ServerListFile != "" || c.Speed.ServerListURL != "") {
		return errors.New("speed.server_list_url and speed.server_list_file are LibreSpeed settings; use speed.server_id for Ookla")
	}
	if !boundedQuantity(c.Storage.Retention, retention, map[string]int64{"h": 1, "d": 24, "w": 168, "y": 8760}, int64(math.MaxInt64/time.Hour)) {
		return errors.New("storage.retention must be a positive number of h, d, w or y within the supported duration range")
	}
	if !boundedQuantity(c.Storage.MaxSize, sizeLimit, map[string]int64{"MB": 1 << 20, "GB": 1 << 30, "TB": 1 << 40}, math.MaxInt64) {
		return errors.New("storage.max_size must be a positive number of MB, GB or TB within the supported size range")
	}
	switch c.Logging.Level {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("logging.level must be debug, info, warn or error")
	}
	if c.Logging.Format != "json" && c.Logging.Format != "text" {
		return errors.New("logging.format must be json or text")
	}

	names := map[string]bool{"gateway": true}
	internetEndpoints := map[string]bool{}
	for i, t := range c.Targets {
		if !targetName.MatchString(t.Name) || names[t.Name] {
			return fmt.Errorf("targets[%d].name %q is invalid, reserved or duplicated", i, t.Name)
		}
		names[t.Name] = true
		if err := t.validate(); err != nil {
			return fmt.Errorf("target %q: %w", t.Name, err)
		}
		if t.Internet {
			endpoint := t.internetHost()
			if internetEndpoints[endpoint] {
				return fmt.Errorf("target %q: internet probe host %q is already counted", t.Name, endpoint)
			}
			internetEndpoints[endpoint] = true
		}
	}
	return nil
}

func (c Config) WantsOokla() bool {
	return c.Features.Speed && c.Speed.Ookla.AcceptTerms && c.SpeedProvider() == "ookla"
}

func (c Config) SpeedProvider() string {
	// Interpret older automatic configurations as Ookla to keep measurements comparable.
	if c.Speed.Provider == "auto" {
		return "ookla"
	}
	return c.Speed.Provider
}

func boundedQuantity(value string, pattern *regexp.Regexp, units map[string]int64, limit int64) bool {
	matches := pattern.FindStringSubmatch(value)
	if matches == nil {
		return false
	}
	number, err := strconv.ParseInt(matches[1], 10, 64)
	return err == nil && number <= limit/units[matches[2]]
}

func (t Target) internetHost() string {
	address := t.Address
	switch t.Type {
	case "http", "https":
		u, _ := url.Parse(address)
		address = u.Hostname()
	case "dns", "tcp":
		host, _, err := net.SplitHostPort(address)
		if err == nil {
			address = host
		}
	}
	if ip := net.ParseIP(address); ip != nil {
		return ip.String()
	}
	return strings.ToLower(strings.TrimSuffix(address, "."))
}

func (t Target) validate() error {
	if t.Type != "dns" && (t.QueryType != "" || t.QueryName != "") {
		return errors.New("query_name and query_type are only supported for DNS targets")
	}
	switch t.Type {
	case "icmp":
		if !validHost(t.Address) {
			return errors.New("address must be an IP or hostname")
		}
	case "http", "https":
		if !validURL(t.Address, t.Type) {
			return fmt.Errorf("address must be a valid %s URL without credentials or fragment", t.Type)
		}
	case "dns", "tcp":
		host, port, err := net.SplitHostPort(t.Address)
		if t.Type == "dns" && validHost(t.Address) {
			host, port, err = t.Address, "53", nil
		}
		portNumber, portErr := strconv.ParseUint(port, 10, 16)
		if err != nil || !validHost(host) || portErr != nil || portNumber == 0 {
			return errors.New("address must be a valid host:port (port defaults to 53 for DNS)")
		}
		if t.Type == "dns" {
			if !validQueryName(t.QueryName) {
				return errors.New("query_name must be a DNS name")
			}
			switch t.QueryType {
			case "", "A", "AAAA", "CNAME", "MX", "NS", "TXT", "SOA", "PTR", "SRV", "CAA":
			default:
				return fmt.Errorf("unsupported query_type %q", t.QueryType)
			}
		}
	default:
		return fmt.Errorf("unsupported type %q (use icmp, dns, http, https or tcp)", t.Type)
	}
	return nil
}

func validHost(value string) bool {
	if net.ParseIP(value) != nil {
		return true
	}
	return validLabels(value, hostName)
}

func validQueryName(value string) bool {
	return value == "." || (net.ParseIP(strings.TrimSuffix(value, ".")) == nil && validLabels(value, dnsLabel))
}

func validLabels(value string, labelPattern *regexp.Regexp) bool {
	value = strings.TrimSuffix(value, ".")
	if len(value) > 253 {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if !labelPattern.MatchString(label) {
			return false
		}
	}
	return true
}

func validURL(value, scheme string) bool {
	u, err := url.Parse(value)
	if err != nil || u.User != nil || strings.Contains(value, "#") || !validHost(u.Hostname()) {
		return false
	}
	if port := u.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return false
		}
	}
	return (u.Scheme == "http" || u.Scheme == "https") && (scheme == "" || u.Scheme == scheme)
}
