package config

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v2"
)

type fields = map[string]any

func (c Config) Render(output, hostProc, secrets string, log *slog.Logger) error {
	var targets []Target
	if c.Features.Network {
		targets = append(targets, c.Targets...)
	}
	if c.Features.Gateway {
		address := c.Gateway.Address
		if address == "auto" {
			detected, err := discoverGateway(hostProc)
			if err != nil {
				log.Warn("gateway auto detection unavailable; configure gateway.address explicitly", "error", err)
			}
			address = detected
		}
		if address != "" {
			targets = append(targets, Target{Name: "gateway", Type: "icmp", Address: address})
			log.Info("gateway probe configured", "address", address)
		}
	}

	modules := fields{}
	jobs := []fields{
		scrape("prometheus", "localhost:9090", Timing{15 * time.Second, 5 * time.Second}),
		scrape("blackbox", "blackbox:9115", Timing{15 * time.Second, 5 * time.Second}),
		scrape("linkgrade", "linkgrade:8080", Timing{5 * time.Second, 2 * time.Second}),
	}
	if c.Features.Host {
		network := scrape("host-network", "linkgrade:8080", c.Measurements.Host)
		network["metrics_path"] = "/host-metrics"
		jobs = append(jobs, scrape("node", "node:9100", c.Measurements.Host), network)
	}
	internetCount := 0
	for _, t := range targets {
		timing := c.probeTiming(t.Type)
		module := "probe_" + t.Name
		modules[module] = probeModule(t, timing.Timeout)
		role := "service"
		if t.Internet {
			internetCount++
			role = "internet"
		} else if t.Name == "gateway" {
			role = "gateway"
		}
		address := t.Address
		if t.Type == "dns" {
			if _, _, err := net.SplitHostPort(address); err != nil {
				address = net.JoinHostPort(address, "53")
			}
		}
		job := scrape(module, address, Timing{timing.Interval, timing.Interval})
		job["metrics_path"] = "/probe"
		job["params"] = map[string][]string{"module": {module}}
		job["static_configs"] = []fields{{"targets": []string{address}, "labels": map[string]string{
			"instance": t.Name, "target": address, "probe_type": t.Type, "role": role,
		}}}
		job["relabel_configs"] = []fields{
			{"source_labels": []string{"__address__"}, "target_label": "__param_target"},
			{"target_label": "__address__", "replacement": "blackbox:9115"},
		}
		jobs = append(jobs, job)
	}
	prometheus := fields{
		"storage":        fields{"tsdb": fields{"retention": fields{"time": c.Storage.Retention, "size": c.Storage.MaxSize}}},
		"rule_files":     []string{"rules.yaml"},
		"scrape_configs": jobs,
	}
	for name, data := range map[string]fields{
		"prometheus.yaml": prometheus, "blackbox.yaml": {"modules": modules}, "rules.yaml": recordingRules(internetCount),
	} {
		content, err := yaml.Marshal(data)
		if err != nil {
			return fmt.Errorf("marshal %s: %w", name, err)
		}
		if err := atomicWrite(filepath.Join(output, name), content, 0o644); err != nil {
			return err
		}
	}
	if err := ensurePassword(secrets); err != nil {
		return fmt.Errorf("Grafana bootstrap password: %w", err)
	}
	log.Info("monitoring configuration rendered", "probes", len(targets))
	return nil
}

func scrape(job, address string, timing Timing) fields {
	return fields{
		"job_name":        job,
		"scrape_interval": fmt.Sprintf("%dms", timing.Interval.Milliseconds()),
		"scrape_timeout":  fmt.Sprintf("%dms", timing.Timeout.Milliseconds()),
		"static_configs":  []fields{{"targets": []string{address}}},
	}
}

func (c Config) probeTiming(probeType string) Timing {
	switch probeType {
	case "icmp":
		return c.Measurements.ICMP
	case "dns":
		return c.Measurements.DNS
	case "tcp":
		return c.Measurements.TCP
	default:
		return c.Measurements.HTTP
	}
}

func probeModule(t Target, timeout time.Duration) fields {
	prober := t.Type
	if prober == "https" {
		prober = "http"
	}
	var probe fields
	switch prober {
	case "http":
		probe = fields{"method": "GET", "body_size_limit": "2MB"}
		if t.Type == "https" {
			probe["fail_if_not_ssl"] = true
		}
	case "dns":
		record := t.QueryType
		if record == "" {
			record = "A"
		}
		probe = fields{"query_name": t.QueryName, "query_type": record, "transport_protocol": "udp", "valid_rcodes": []string{"NOERROR"}}
	default:
		probe = fields{}
	}
	// Most Pi deployments have IPv4 only. Explicit IPv6 targets can use fallback.
	probe["preferred_ip_protocol"] = "ip4"
	probe["ip_protocol_fallback"] = true
	return fields{"prober": prober, "timeout": timeout.String(), prober: probe}
}

func recordingRules(internetCount int) fields {
	ok := `probe_success and on(job, instance) (up == 1)`
	internet := `linkgrade:probe_success{role="internet"}`
	known := `(max(` + internet + `) == 1)`
	if internetCount >= 2 {
		known += fmt.Sprintf(` or ((max(%s) == 0) and (count(%s) == %d))`, internet, internet, internetCount)
	}
	status := `linkgrade:internet_available or (vector(-1) and (count(up{role="internet"} == 0) > 0)) or vector(-2)`
	return fields{"groups": []fields{{"name": "linkgrade", "interval": "2s", "rules": []fields{
		{"record": "linkgrade:probe_success", "expr": ok},
		{"record": "linkgrade:internet_available", "expr": known},
		{"record": "linkgrade:internet_status", "expr": status},
		{"record": "linkgrade:service_status", "expr": ok + ` or (up{probe_type!=""} == 0) - 1`},
	}}}}
}

func discoverGateway(hostProc string) (string, error) {
	release, err := os.ReadFile(filepath.Join(hostProc, "sys/kernel/osrelease"))
	if err != nil {
		return "", err
	}
	kernel := strings.ToLower(string(release))
	if strings.Contains(kernel, "linuxkit") || strings.Contains(kernel, "microsoft") {
		return "", errors.New("host is a Docker Desktop or WSL VM")
	}
	routes, err := os.Open(filepath.Join(hostProc, "1/net/route"))
	if err != nil {
		return "", err
	}
	defer routes.Close()
	return defaultGateway(routes)
}

func defaultGateway(r io.Reader) (string, error) {
	scanner := bufio.NewScanner(r)
	var best net.IP
	bestMetric := ^uint64(0)
	for scanner.Scan() {
		row := strings.Fields(scanner.Text())
		if len(row) < 8 || row[1] != "00000000" || row[7] != "00000000" {
			continue
		}
		if strings.HasPrefix(row[0], "docker") || strings.HasPrefix(row[0], "br-") {
			continue
		}
		flags, flagsErr := strconv.ParseUint(row[3], 16, 32)
		ip, ipErr := hex.DecodeString(row[2])
		metric, metricErr := strconv.ParseUint(row[6], 10, 64)
		if flagsErr != nil || flags&3 != 3 || ipErr != nil || len(ip) != 4 || metricErr != nil {
			continue
		}
		address := net.IPv4(ip[3], ip[2], ip[1], ip[0])
		if address.IsGlobalUnicast() && metric < bestMetric {
			best, bestMetric = address, metric
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if best == nil {
		return "", errors.New("no IPv4 default gateway in the host routing table")
	}
	return best.String(), nil
}

func ensurePassword(dir string) error {
	path := filepath.Join(dir, "admin-password")
	existing, err := os.ReadFile(path)
	if err == nil {
		if len(existing) == 0 {
			return errors.New("admin-password is empty")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var password [24]byte
	if _, err := rand.Read(password[:]); err != nil {
		return err
	}
	return atomicWrite(path, []byte(hex.EncodeToString(password[:])), 0o444)
}

func atomicWrite(path string, content []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".linkgrade-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(content)
	chmodErr := file.Chmod(mode)
	if err := errors.Join(writeErr, chmodErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
