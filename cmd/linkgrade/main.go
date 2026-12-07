package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"linkgrade/internal/config"
	"linkgrade/internal/speed"
)

const localURL = "http://127.0.0.1:8080"

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("Link Grade command failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("use serve, render, prepare-ookla, validate, health or trigger")
	}
	command := args[0]
	switch command {
	case "health", "trigger":
		method, path := http.MethodGet, "/healthz"
		expect := http.StatusOK
		if command == "trigger" {
			method, path, expect = http.MethodPost, "/api/speedtest", http.StatusAccepted
		}
		client := &http.Client{Timeout: 3 * time.Second}
		req, err := http.NewRequest(method, localURL+path, nil)
		if err != nil {
			return err
		}
		response, err := client.Do(req)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		if response.StatusCode != expect {
			message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
			return fmt.Errorf("HTTP %s: %s", response.Status, message)
		}
		if command == "trigger" {
			_, err = io.Copy(os.Stdout, response.Body)
		}
		return err
	case "serve", "render", "prepare-ookla", "validate":
	default:
		return fmt.Errorf("unknown command %q", command)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	path := flags.String("config", "/config/linkgrade.yaml", "central configuration file")
	hostProc := flags.String("host-proc", "/host/proc", "host procfs mount")
	output := flags.String("output", "/generated", "generated configuration directory")
	secrets := flags.String("secrets", "/secrets", "Grafana bootstrap secret directory")
	listen := flags.String("listen", ":8080", "collector HTTP address")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	c, err := config.Load(*path)
	if err != nil {
		return err
	}
	log := newLogger(c)
	switch command {
	case "render":
		return c.Render(*output, *hostProc, *secrets, log)
	case "prepare-ookla":
		prepareOokla(c, log)
		return nil
	case "validate":
		log.Info("configuration is valid")
		return nil
	default:
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return serve(ctx, *listen, *hostProc, c, log)
	}
}

func prepareOokla(c config.Config, log *slog.Logger) {
	if !c.WantsOokla() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "/usr/local/share/linkgrade/install-ookla.sh", "/opt")
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		log.Warn("Ookla setup failed", "error", err, "output", string(output))
		return
	}
	log.Debug("Ookla CLI ready", "output", string(output))
}

func newLogger(c config.Config) *slog.Logger {
	var level slog.Level
	_ = level.UnmarshalText([]byte(c.Logging.Level))
	options := &slog.HandlerOptions{Level: level}
	if c.Logging.Format == "text" {
		return slog.New(slog.NewTextHandler(os.Stdout, options))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, options))
}

func serve(parent context.Context, address, hostProc string, c config.Config, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var runner *speed.Runner
	providerName := c.SpeedProvider()
	unavailable := "speed tests are disabled"
	scheduled := make(chan struct{})
	if c.Features.Speed {
		provider, err := speedProvider(c)
		if err != nil {
			unavailable = err.Error()
			log.Warn("speed provider unavailable", "provider", providerName, "error", err)
		}
		if provider != nil {
			providerName = provider.Name()
			runner = speed.NewRunner(provider, c.Speed.Timeout, log)
		}
	}
	if runner != nil {
		go func() {
			defer close(scheduled)
			runner.Schedule(ctx, c.Speed.Interval, c.Speed.RunOnStart)
		}()
	} else {
		close(scheduled)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /api/speedtest", func(w http.ResponseWriter, _ *http.Request) {
		if runner == nil {
			http.Error(w, unavailable, http.StatusServiceUnavailable)
			return
		}
		if err := runner.Trigger(ctx, "manual"); err != nil {
			if errors.Is(err, speed.ErrBusy) {
				http.Error(w, err.Error(), http.StatusConflict)
			} else {
				http.Error(w, "collector is stopping", http.StatusServiceUnavailable)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprintln(w, `{"status":"accepted"}`)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Write([]byte("# TYPE linkgrade_isp_expected_bits_per_second gauge\n"))
		for _, rate := range []struct {
			direction string
			mbps      float64
		}{{"download", c.ISP.Download}, {"upload", c.ISP.Upload}} {
			if rate.mbps > 0 {
				fmt.Fprintf(w, "linkgrade_isp_expected_bits_per_second{direction=%q} %g\n", rate.direction, rate.mbps*1e6)
			}
		}
		fmt.Fprintf(w, "# TYPE linkgrade_speed_enabled gauge\nlinkgrade_speed_enabled %d\n", metricBool(c.Features.Speed))
		fmt.Fprintf(w, "# TYPE linkgrade_speed_ready gauge\nlinkgrade_speed_ready{provider=%q} %d\n",
			providerName, metricBool(runner != nil))
		if runner != nil {
			fmt.Fprintf(w, "# TYPE linkgrade_speed_freshness_limit_seconds gauge\nlinkgrade_speed_freshness_limit_seconds %g\n",
				(c.Speed.Interval + c.Speed.Timeout).Seconds())
			runner.WriteMetrics(w)
		}
	})
	if c.Features.Host {
		mux.HandleFunc("GET /host-metrics", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			writeHostNetwork(w, hostProc)
		})
	}
	server := &http.Server{
		Addr: address, Handler: mux, ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError),
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.ListenAndServe() }()
	log.Info("collector listening", "address", address)
	var err error
	select {
	case <-ctx.Done():
	case err = <-serverDone:
		cancel()
	}
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	shutdownErr := server.Shutdown(shutdown)
	<-scheduled
	if runner != nil {
		runner.Wait()
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return errors.Join(err, shutdownErr)
}

func speedProvider(c config.Config) (speed.Provider, error) {
	switch c.SpeedProvider() {
	case "ookla":
		return speed.NewOokla(c.Speed.ServerID, c.Speed.Ookla.AcceptTerms)
	case "librespeed":
		return speed.LibreSpeed{
			ServerID: c.Speed.ServerID, ServerListURL: c.Speed.ServerListURL, ServerListFile: c.Speed.ServerListFile,
		}, nil
	case "mock":
		return speed.Mock{}, nil
	default:
		return nil, fmt.Errorf("unknown speed provider %q", c.Speed.Provider)
	}
}

func metricBool(enabled bool) int {
	if enabled {
		return 1
	}
	return 0
}
