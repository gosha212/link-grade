package speed

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

type Outcome string

const (
	Success  Outcome = "success"
	Failure  Outcome = "failure"
	Timeout  Outcome = "timeout"
	Canceled Outcome = "canceled"
)

var ErrBusy = errors.New("a speed test is already running")

type attempt struct {
	Finished time.Time
	Duration time.Duration
	Outcome  Outcome
}

type measurement struct {
	Result
	Finished time.Time
}

type state struct {
	Running     bool
	LastAttempt attempt
	LastSuccess measurement
	Counts      map[Outcome]uint64
	Bytes       map[string]uint64
	LastEvents  map[Outcome]attempt
}

type Runner struct {
	provider Provider
	timeout  time.Duration
	log      *slog.Logger

	mu sync.Mutex
	s  state
	wg sync.WaitGroup
}

func NewRunner(provider Provider, timeout time.Duration, log *slog.Logger) *Runner {
	return &Runner{provider: provider, timeout: timeout, log: log, s: state{
		Counts: map[Outcome]uint64{Success: 0, Failure: 0, Timeout: 0, Canceled: 0},
		Bytes:  map[string]uint64{}, LastEvents: map[Outcome]attempt{},
	}}
}

func (r *Runner) Trigger(ctx context.Context, source string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.s.Running {
		return ErrBusy
	}
	r.s.Running = true
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.measure(ctx, source)
	}()
	return nil
}

// Wait must be called after the HTTP server and scheduler stop accepting triggers.
func (r *Runner) Wait() { r.wg.Wait() }

func (r *Runner) Schedule(ctx context.Context, interval time.Duration, runOnStart bool) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	if runOnStart {
		_ = r.Trigger(ctx, "startup")
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if errors.Is(r.Trigger(ctx, "scheduled"), ErrBusy) {
				r.log.Debug("scheduled speed test skipped", "reason", "already running")
			}
		}
	}
}

func (r *Runner) measure(parent context.Context, source string) {
	ctx, cancel := context.WithTimeout(parent, r.timeout)
	defer cancel()
	started := time.Now()
	r.log.Info("speed test started", "provider", r.provider.Name(), "source", source)
	result, err := r.provider.Measure(ctx)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	outcome := Success
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		outcome = Timeout
	case errors.Is(err, context.Canceled):
		outcome = Canceled
	case err != nil:
		outcome = Failure
	}
	finished := time.Now()
	r.mu.Lock()
	r.s.Running = false
	r.s.LastAttempt = attempt{Finished: finished, Duration: finished.Sub(started), Outcome: outcome}
	r.s.Counts[outcome]++
	r.s.LastEvents[outcome] = r.s.LastAttempt
	if outcome == Success {
		r.s.LastSuccess = measurement{Result: result, Finished: finished}
		if result.ReceivedBytes != nil {
			r.s.Bytes["download"] += *result.ReceivedBytes
		}
		if result.SentBytes != nil {
			r.s.Bytes["upload"] += *result.SentBytes
		}
	}
	r.mu.Unlock()

	if err != nil {
		r.log.Warn("speed test ended", "provider", r.provider.Name(), "outcome", outcome, "error", err)
		return
	}
	r.log.Info("speed test completed", "provider", r.provider.Name(), "server", result.Server,
		"duration_ms", finished.Sub(started).Milliseconds(),
		"download_bps", result.DownloadBPS, "upload_bps", result.UploadBPS)
}
