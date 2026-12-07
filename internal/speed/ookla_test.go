package speed

import (
	"os"
	"strings"
	"testing"
)

func TestOoklaReport(t *testing.T) {
	raw, err := os.ReadFile("testdata/ookla-v1.2.0.json")
	if err != nil {
		t.Fatal(err)
	}
	result, err := parseOokla(raw)
	if err != nil {
		t.Fatal(err)
	}
	if result.DownloadBPS != 1e8 || result.UploadBPS != 2e7 ||
		*result.ReceivedBytes != 25e6 || *result.SentBytes != 5e6 ||
		*result.PingSeconds != .0095 || *result.JitterSeconds != 0 ||
		*result.DownloadLoad.LatencySeconds != .0245 || *result.DownloadLoad.JitterSeconds != .002 ||
		*result.UploadLoad.LatencySeconds != .083 || *result.UploadLoad.JitterSeconds != .007 ||
		*result.PacketLoss != .0125 || result.ServerID != "41337" || result.ServerAddress != "speed.example.test:8080" {
		t.Fatalf("unexpected normalized Ookla result: %+v", result)
	}
}

func TestOoklaOptionalMeasurements(t *testing.T) {
	raw := `{"type":"result","download":{"bandwidth":0},"upload":{"bandwidth":125,"bytes":0},
		"packetLoss":null,"server":{"id":42,"host":"2001:db8::1","port":8080}}`
	result, err := parseOokla([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if result.DownloadBPS != 0 || result.ReceivedBytes != nil || result.SentBytes == nil || *result.SentBytes != 0 ||
		result.PacketLoss != nil || result.PingSeconds != nil || result.UploadLoad.LatencySeconds != nil ||
		result.ServerAddress != "[2001:db8::1]:8080" {
		t.Fatalf("optional measurements lost missing/zero distinction: %+v", result)
	}
}

func TestOoklaInvalidResult(t *testing.T) {
	for _, raw := range []string{
		`{"type":"ping"}`,
		`{"type":"result","download":{},"upload":{"bandwidth":1},"server":{"id":1}}`,
		`{"type":"result","download":{"bandwidth":1},"upload":{"bandwidth":1},"packetLoss":101,"server":{"id":1}}`,
		`{"type":"result","download":{"bandwidth":1},"upload":{"bandwidth":1},"ping":{"latency":-1},"server":{"id":1}}`,
		`{"type":"result","download":{"bandwidth":1},"upload":{"bandwidth":1}}`,
	} {
		if _, err := parseOokla([]byte(raw)); err == nil {
			t.Errorf("invalid Ookla result accepted: %s", raw)
		}
	}
}

func TestOoklaRequiresOperatorOptIn(t *testing.T) {
	p, err := NewOokla(0, false)
	if p != nil || err == nil || !strings.Contains(err.Error(), "operator opt-in") {
		t.Fatalf("unapproved Ookla provider: %v, %v", p, err)
	}
}
