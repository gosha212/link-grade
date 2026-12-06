package speed

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLibreSpeedParser(t *testing.T) {
	raw := `[{"download":123.4,"upload":0,"ping":10.5,"jitter":0,"bytes_received":200003,"bytes_sent":0,
	"server":{"name":"City","url":"https://someone:secret@speed.example/test?q=secret"}}]`
	r, err := parseLibreSpeed([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if r.DownloadBPS != 123400000 || r.UploadBPS != 0 || *r.PingSeconds != .0105 ||
		*r.JitterSeconds != 0 || *r.ReceivedBytes != 200003 || *r.SentBytes != 0 ||
		r.Server != "City" || r.ServerURL != "https://speed.example/test" {
		t.Fatalf("wrong LibreSpeed result: %+v", r)
	}

	r, err = parseLibreSpeed([]byte(`[{"download":10,"upload":1,"server":{"url":"https://speed.example"}}]`))
	if err != nil || r.PingSeconds != nil || r.JitterSeconds != nil || r.SentBytes != nil ||
		r.ReceivedBytes != nil || r.Server != "speed.example" {
		t.Fatalf("unsupported fields must be absent: %+v, %v", r, err)
	}

	for _, tc := range []string{
		`[]`, `null`, `{}`, `[{},{}]`, `{"broken"`,
		`[{"download":-1,"upload":1,"server":{"url":"https://speed.example"}}]`,
		`[{"download":1,"upload":null,"server":{"url":"https://speed.example"}}]`,
		`[{"download":1,"upload":1,"ping":-1,"server":{"url":"https://speed.example"}}]`,
		`[{"download":1,"upload":1,"bytes_received":-1,"server":{"url":"https://speed.example"}}]`,
		`[{"download":1,"upload":1,"server":{"url":"bad"}}]`,
	} {
		if _, err := parseLibreSpeed([]byte(tc)); err == nil {
			t.Errorf("expected error for %s", tc)
		}
	}
}

func TestMockIsDeterministic(t *testing.T) {
	p := Mock{}
	a, err := p.Measure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Measure(context.Background())
	if err != nil || !reflect.DeepEqual(a, b) || p.Name() != "mock" {
		t.Fatalf("mock is unstable: %+v, %+v, %v", a, b, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Measure(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("mock ignored canceled context: %v", err)
	}
}

type providerFunc func(context.Context) (Result, error)

func (providerFunc) Name() string { return "test" }

func (f providerFunc) Measure(ctx context.Context) (Result, error) { return f(ctx) }

func testRunner(f providerFunc, timeout time.Duration) *Runner {
	return NewRunner(f, timeout, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestRunnerConcurrencyAndCancellation(t *testing.T) {
	entered := make(chan struct{})
	r := testRunner(func(ctx context.Context) (Result, error) {
		close(entered)
		<-ctx.Done()
		return Result{}, ctx.Err()
	}, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.Trigger(ctx, "manual"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("test did not start")
	}
	var running bytes.Buffer
	r.WriteMetrics(&running)
	if !strings.Contains(running.String(), `linkgrade_speed_running{provider="test"} 1`) {
		t.Fatal("running state missing")
	}
	if err := r.Trigger(ctx, "scheduled"); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected concurrent trigger to fail, got %v", err)
	}
	cancel()
	r.Wait()
	if r.s.LastAttempt.Outcome != Canceled || r.s.Running || r.s.Counts[Canceled] != 1 {
		t.Fatalf("wrong cancel status: %+v", r.s)
	}
	if err := r.Trigger(ctx, "manual"); !errors.Is(err, context.Canceled) {
		t.Fatalf("accepted canceled trigger: %v", err)
	}
}

func TestRunnerTimeoutPreservesLastSuccess(t *testing.T) {
	call := 0
	r := testRunner(func(ctx context.Context) (Result, error) {
		call++
		if call == 1 {
			return (Mock{}).Measure(ctx)
		}
		<-ctx.Done()
		// Even when an engine returns a result during cancellation, it is late.
		return Result{DownloadBPS: 999}, nil
	}, 50*time.Millisecond)
	for i := 0; i < 2; i++ {
		if err := r.Trigger(context.Background(), "test"); err != nil {
			t.Fatal(err)
		}
		r.Wait()
	}
	if r.s.LastAttempt.Outcome != Timeout || r.s.LastSuccess.DownloadBPS != 120e6 || r.s.Bytes["download"] != 24e6 {
		t.Fatalf("timeout corrupted previous metrics: %+v", r.s)
	}
}

func TestScheduler(t *testing.T) {
	for _, runOnStart := range []bool{false, true} {
		ran := make(chan struct{}, 1)
		r := testRunner(func(_ context.Context) (Result, error) {
			select {
			case ran <- struct{}{}:
			default:
			}
			return Result{}, nil
		}, time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		interval := 30 * time.Millisecond
		if runOnStart {
			interval = time.Hour
		}
		go func() {
			r.Schedule(ctx, interval, runOnStart)
			close(done)
		}()
		select {
		case <-ran:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("scheduler did not run (run_on_start=%t)", runOnStart)
		}
		cancel()
		<-done
		r.Wait()
	}
}

func TestPrometheusMetrics(t *testing.T) {
	zero := float64(0)
	zeroBytes := uint64(0)
	r := testRunner(func(_ context.Context) (Result, error) {
		return Result{
			DownloadBPS: 10e6, UploadBPS: 0, PingSeconds: &zero,
			Server: "server \"two\"\nline", SentBytes: &zeroBytes,
		}, nil
	}, time.Second)
	var out bytes.Buffer
	r.WriteMetrics(&out)
	if strings.Contains(out.String(), `linkgrade_speed_bits_per_second{`) ||
		strings.Contains(out.String(), `linkgrade_speed_last_success_timestamp_seconds{`) {
		t.Fatal("measurement present before first test")
	}
	if err := r.Trigger(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	r.Wait()
	out.Reset()
	r.WriteMetrics(&out)
	for _, expected := range []string{
		`linkgrade_speed_attempts_total{provider="test",outcome="success"} 1`,
		`linkgrade_speed_last_attempt_success{provider="test"} 1`,
		`linkgrade_speed_bits_per_second{provider="test",direction="upload"} 0`,
		`linkgrade_speed_idle_latency_seconds{provider="test"} 0`,
		`server="server \"two\"\nline"`,
		`linkgrade_speed_transferred_bytes_total{provider="test",direction="upload"} 0`,
		`linkgrade_speed_sample_bits_per_second{`,
	} {
		if !strings.Contains(out.String(), expected) {
			t.Errorf("missing %q in metrics:\n%s", expected, out.String())
		}
	}
	for _, unsupported := range []string{
		`linkgrade_speed_idle_jitter_seconds{`,
		`linkgrade_speed_loaded_latency_seconds{`,
		`linkgrade_speed_transferred_bytes_total{provider="test",direction="download"}`,
	} {
		if strings.Contains(out.String(), unsupported) {
			t.Errorf("fabricated unsupported series %q", unsupported)
		}
	}
}
