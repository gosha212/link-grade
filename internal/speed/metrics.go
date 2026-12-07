package speed

import (
	"fmt"
	"io"
	"maps"
	"strings"
	"time"
)

func (r *Runner) WriteMetrics(w io.Writer) {
	r.mu.Lock()
	s := r.s
	s.Bytes = maps.Clone(s.Bytes)
	s.Counts = maps.Clone(s.Counts)
	s.LastEvents = maps.Clone(s.LastEvents)
	r.mu.Unlock()

	labels := `provider="` + labelValue(r.provider.Name()) + `"`
	gauge(w, "running", "Whether a speed test is currently running.", labels, boolNumber(s.Running))
	metric := "linkgrade_speed_attempts_total"
	fmt.Fprintf(w, "# HELP %s Completed speed test attempts.\n# TYPE %s counter\n", metric, metric)
	for _, outcome := range []Outcome{Success, Failure, Timeout, Canceled} {
		fmt.Fprintf(w, "%s{%s,outcome=%q} %d\n", metric, labels, outcome, s.Counts[outcome])
	}
	metric = "linkgrade_speed_transferred_bytes_total"
	fmt.Fprintf(w, "# HELP %s Reported payload bytes in successful tests.\n# TYPE %s counter\n", metric, metric)
	for _, direction := range []string{"download", "upload"} {
		if value, ok := s.Bytes[direction]; ok {
			fmt.Fprintf(w, "%s{%s,direction=%q} %d\n", metric, labels, direction, value)
		}
	}
	if !s.LastAttempt.Finished.IsZero() {
		gauge(w, "last_attempt_timestamp_seconds", "Completion time of the most recent speed test.", labels, unixSeconds(s.LastAttempt.Finished))
		gauge(w, "last_attempt_success", "Whether the most recent completed speed test succeeded.", labels, boolNumber(s.LastAttempt.Outcome == Success))
		gauge(w, "last_attempt_duration_seconds", "Duration of the most recent speed test.", labels, s.LastAttempt.Duration.Seconds())
	}
	metric = "linkgrade_speed_attempt_event"
	fmt.Fprintf(w, "# HELP %s One timestamped sample per observed outcome.\n# TYPE %s gauge\n", metric, metric)
	for _, outcome := range []Outcome{Success, Failure, Timeout, Canceled} {
		if event, ok := s.LastEvents[outcome]; ok {
			fmt.Fprintf(w, "%s{%s,outcome=%q} 1 %d\n", metric, labels, outcome, event.Finished.UnixMilli())
		}
	}
	if s.LastSuccess.Finished.IsZero() {
		return
	}
	m := s.LastSuccess
	gauge(w, "last_success_timestamp_seconds", "Completion time of the last successful speed test.", labels, unixSeconds(m.Finished))
	serverLabels := fmt.Sprintf(`%s,server="%s",server_url="%s",server_id="%s",server_address="%s"`,
		labels, labelValue(m.Server), labelValue(m.ServerURL), labelValue(m.ServerID), labelValue(m.ServerAddress))
	gauge(w, "server_info", "Provider and server for the last successful test.", serverLabels, 1)
	fmt.Fprintln(w, "# TYPE linkgrade_speed_sample_timestamp_seconds gauge")
	fmt.Fprintf(w, "linkgrade_speed_sample_timestamp_seconds{%s} %.3f %d\n",
		serverLabels, unixSeconds(m.Finished), m.Finished.UnixMilli())
	for _, metric := range []string{
		"bits_per_second", "sample_bits_per_second", "hourly_sample_bits_per_second", "sample_payload_bytes",
		"loaded_latency_seconds", "loaded_jitter_seconds",
	} {
		fmt.Fprintf(w, "# TYPE linkgrade_speed_%s gauge\n", metric)
	}
	for _, direction := range []struct {
		name  string
		rate  float64
		bytes *uint64
		load  Load
	}{
		{"download", m.DownloadBPS, m.ReceivedBytes, m.DownloadLoad},
		{"upload", m.UploadBPS, m.SentBytes, m.UploadLoad},
	} {
		fmt.Fprintf(w, "linkgrade_speed_bits_per_second{%s,direction=%q} %g\n", labels, direction.name, direction.rate)
		fmt.Fprintf(w, "linkgrade_speed_sample_bits_per_second{%s,direction=%q} %g %d\n",
			serverLabels, direction.name, direction.rate, m.Finished.UnixMilli())
		fmt.Fprintf(w, "linkgrade_speed_hourly_sample_bits_per_second{%s,direction=%q,hour=%q} %g %d\n",
			serverLabels, direction.name, fmt.Sprintf("%02d", m.Finished.UTC().Hour()), direction.rate, m.Finished.UnixMilli())
		if direction.bytes != nil {
			fmt.Fprintf(w, "linkgrade_speed_sample_payload_bytes{%s,direction=%q} %d %d\n",
				serverLabels, direction.name, *direction.bytes, m.Finished.UnixMilli())
		}
		if v := direction.load.LatencySeconds; v != nil {
			fmt.Fprintf(w, "linkgrade_speed_loaded_latency_seconds{%s,direction=%q} %g\n", labels, direction.name, *v)
		}
		if v := direction.load.JitterSeconds; v != nil {
			fmt.Fprintf(w, "linkgrade_speed_loaded_jitter_seconds{%s,direction=%q} %g\n", labels, direction.name, *v)
		}
	}
	if m.PingSeconds != nil {
		gauge(w, "idle_latency_seconds", "Pre-transfer speed test server latency.", labels, *m.PingSeconds)
	}
	if m.JitterSeconds != nil {
		gauge(w, "idle_jitter_seconds", "Pre-transfer speed test server jitter.", labels, *m.JitterSeconds)
	}
	if m.PacketLoss != nil {
		gauge(w, "packet_loss_ratio", "Packet loss reported by the speed test server as a fraction.", labels, *m.PacketLoss)
	}
}

func gauge(w io.Writer, suffix, help, labels string, value float64) {
	metric := "linkgrade_speed_" + suffix
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s{%s} %g\n", metric, help, metric, metric, labels, value)
}

func labelValue(s string) string {
	return strings.NewReplacer("\\", "\\\\", "\n", "\\n", `"`, `\"`).Replace(s)
}

func unixSeconds(t time.Time) float64 {
	return float64(t.UnixMilli()) / 1e3
}

func boolNumber(flag bool) float64 {
	if flag {
		return 1
	}
	return 0
}
