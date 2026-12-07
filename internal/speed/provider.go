package speed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
)

type Provider interface {
	Name() string
	Measure(context.Context) (Result, error)
}

type Result struct {
	DownloadBPS   float64
	UploadBPS     float64
	PingSeconds   *float64
	JitterSeconds *float64
	DownloadLoad  Load
	UploadLoad    Load
	PacketLoss    *float64
	ReceivedBytes *uint64
	SentBytes     *uint64
	Server        string
	ServerID      string
	ServerAddress string
	ServerURL     string
}

type Load struct {
	LatencySeconds *float64
	JitterSeconds  *float64
}

type LibreSpeed struct {
	ServerID       int
	ServerListURL  string
	ServerListFile string
}

func (LibreSpeed) Name() string { return "librespeed" }

func (p LibreSpeed) Measure(ctx context.Context) (Result, error) {
	args := []string{"--json", "--telemetry-level", "disabled", "--no-icmp"}
	if p.ServerListFile == "" && p.ServerListURL == "" {
		args = append(args, "--secure")
	}
	if p.ServerID > 0 {
		args = append(args, "--server", strconv.Itoa(p.ServerID))
	}
	if p.ServerListURL != "" {
		args = append(args, "--server-json", p.ServerListURL)
	}
	if p.ServerListFile != "" {
		args = append(args, "--local-json", p.ServerListFile)
	}
	output, err := runCLI(ctx, "librespeed-cli", exec.CommandContext(ctx, "librespeed-cli", args...))
	if err != nil {
		return Result{}, err
	}
	return parseLibreSpeed(output)
}

func runCLI(ctx context.Context, name string, cmd *exec.Cmd) ([]byte, error) {
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return nil, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return output, nil
}

func parseLibreSpeed(raw []byte) (Result, error) {
	var reports []struct {
		Download      *float64 `json:"download"`
		Upload        *float64 `json:"upload"`
		Ping          *float64 `json:"ping"`
		Jitter        *float64 `json:"jitter"`
		BytesSent     *uint64  `json:"bytes_sent"`
		BytesReceived *uint64  `json:"bytes_received"`
		Server        struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"server"`
	}
	if err := json.Unmarshal(raw, &reports); err != nil {
		return Result{}, fmt.Errorf("invalid LibreSpeed JSON: %w", err)
	}
	if len(reports) != 1 {
		return Result{}, fmt.Errorf("expected one LibreSpeed report, got %d", len(reports))
	}
	report := reports[0]
	for name, value := range map[string]*float64{
		"download": report.Download, "upload": report.Upload,
	} {
		if value == nil || *value < 0 || math.IsInf(*value*1e6, 0) {
			return Result{}, fmt.Errorf("missing or invalid LibreSpeed %s throughput", name)
		}
	}
	for name, value := range map[string]*float64{"ping": report.Ping, "jitter": report.Jitter} {
		if value != nil {
			if *value < 0 {
				return Result{}, fmt.Errorf("invalid LibreSpeed %s", name)
			}
			*value /= 1e3
		}
	}
	serverURL, err := url.Parse(report.Server.URL)
	if err != nil || (serverURL.Scheme != "http" && serverURL.Scheme != "https") || serverURL.Hostname() == "" {
		return Result{}, errors.New("missing or invalid LibreSpeed server URL")
	}
	// Avoid exporting credentials, tracking parameters or other URL metadata as labels.
	serverURL.User, serverURL.RawQuery, serverURL.Fragment = nil, "", ""
	serverURL.ForceQuery = false
	name := strings.TrimSpace(report.Server.Name)
	if name == "" {
		name = serverURL.Hostname()
	}
	// LibreSpeed 1.0.15 emits decimal Mbit/s in JSON, even with --bytes.
	return Result{
		DownloadBPS: *report.Download * 1e6, UploadBPS: *report.Upload * 1e6,
		PingSeconds: report.Ping, JitterSeconds: report.Jitter,
		ReceivedBytes: report.BytesReceived, SentBytes: report.BytesSent,
		Server: name, ServerURL: serverURL.String(),
	}, nil
}

type Mock struct{}

func (Mock) Name() string { return "mock" }

func (Mock) Measure(ctx context.Context) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	ping, jitter := 0.014, 0.002
	received, sent := uint64(24_000_000), uint64(4_000_000)
	return Result{
		DownloadBPS: 120e6, UploadBPS: 20e6, PingSeconds: &ping, JitterSeconds: &jitter,
		ReceivedBytes: &received, SentBytes: &sent, Server: "deterministic mock",
	}, nil
}
