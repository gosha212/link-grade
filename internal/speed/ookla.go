package speed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
)

type ookla struct {
	serverID int
	binary   string
}

func NewOokla(serverID int, acceptTerms bool) (Provider, error) {
	if !acceptTerms {
		return nil, errors.New("Ookla needs operator opt-in: review README.md and set speed.ookla.accept_terms")
	}
	for _, path := range []string{"/opt/ookla/speedtest", "/config/ookla/speedtest"} {
		if binary, err := exec.LookPath(path); err == nil {
			return ookla{serverID: serverID, binary: binary}, nil
		}
	}
	return nil, errors.New("Ookla CLI unavailable: see docker compose logs ookla-setup")
}

func (ookla) Name() string { return "ookla" }

func (p ookla) Measure(ctx context.Context) (Result, error) {
	args := []string{"--accept-license", "--accept-gdpr", "--format=json", "--progress=no"}
	if p.serverID > 0 {
		args = append(args, "--server-id="+strconv.Itoa(p.serverID))
	}
	cmd := exec.CommandContext(ctx, p.binary, args...)
	cmd.Env = append(cmd.Environ(), "HOME=/tmp", "XDG_CONFIG_HOME=/tmp")
	output, err := runCLI(ctx, "Ookla Speedtest CLI", cmd)
	if err != nil {
		return Result{}, err
	}
	return parseOokla(output)
}

type ooklaTransfer struct {
	Bandwidth *uint64 `json:"bandwidth"`
	Bytes     *uint64 `json:"bytes"`
	Latency   struct {
		IQM    *float64 `json:"iqm"`
		Jitter *float64 `json:"jitter"`
	} `json:"latency"`
}

func parseOokla(raw []byte) (Result, error) {
	var report struct {
		Type string `json:"type"`
		Ping struct {
			Latency *float64 `json:"latency"`
			Jitter  *float64 `json:"jitter"`
		} `json:"ping"`
		Download   ooklaTransfer `json:"download"`
		Upload     ooklaTransfer `json:"upload"`
		PacketLoss *float64      `json:"packetLoss"`
		Server     struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
			Host string `json:"host"`
			Port int    `json:"port"`
		} `json:"server"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return Result{}, fmt.Errorf("invalid Ookla JSON: %w", err)
	}
	if report.Type != "result" || report.Download.Bandwidth == nil || report.Upload.Bandwidth == nil {
		return Result{}, errors.New("Ookla JSON must be a completed result with both transfer rates")
	}
	if report.Server.ID <= 0 {
		return Result{}, errors.New("missing or invalid Ookla server ID")
	}
	for _, reading := range []*float64{
		report.Ping.Latency, report.Ping.Jitter, report.Download.Latency.IQM, report.Download.Latency.Jitter,
		report.Upload.Latency.IQM, report.Upload.Latency.Jitter,
	} {
		if reading != nil {
			if *reading < 0 {
				return Result{}, errors.New("Ookla latency and jitter must be nonnegative")
			}
			*reading /= 1e3
		}
	}
	if report.PacketLoss != nil {
		if *report.PacketLoss < 0 || *report.PacketLoss > 100 {
			return Result{}, errors.New("Ookla packet loss must be between 0 and 100 percent")
		}
		*report.PacketLoss /= 100
	}
	name, address := strings.TrimSpace(report.Server.Name), strings.TrimSpace(report.Server.Host)
	if name == "" {
		name = address
	}
	if name == "" {
		name = "Server " + strconv.Itoa(report.Server.ID)
	}
	if address != "" && report.Server.Port > 0 && report.Server.Port <= 65535 {
		address = net.JoinHostPort(address, strconv.Itoa(report.Server.Port))
	}
	return Result{
		DownloadBPS: 8 * float64(*report.Download.Bandwidth), UploadBPS: 8 * float64(*report.Upload.Bandwidth),
		PingSeconds: report.Ping.Latency, JitterSeconds: report.Ping.Jitter, PacketLoss: report.PacketLoss,
		DownloadLoad:  Load{report.Download.Latency.IQM, report.Download.Latency.Jitter},
		UploadLoad:    Load{report.Upload.Latency.IQM, report.Upload.Latency.Jitter},
		ReceivedBytes: report.Download.Bytes, SentBytes: report.Upload.Bytes,
		Server: name, ServerID: strconv.Itoa(report.Server.ID), ServerAddress: address,
	}, nil
}
