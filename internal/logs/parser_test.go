package logs

import (
	"strings"
	"testing"

	"github.com/hardikshah/k8s-incidents-agent/internal/model"
)

func TestParseMixedLogFormats(t *testing.T) {
	input := `2026-12-08T10:00:00Z INFO starting worker
{"ts":"2026-12-08T10:00:02Z","level":"error","msg":"db connect failed","err":"dial tcp 10.0.0.5:5432: connect: connection refused"}
E1208 10:00:03.123456 1 reflector.go:140] Failed to watch *v1.ConfigMap: forbidden
Warning  BackOff  1m  kubelet  Back-off restarting failed container
`

	entries, summary, err := Parse(strings.NewReader(input), "test.log")
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}

	if summary.TotalLines != 4 {
		t.Fatalf("expected 4 parsed lines, got %d", summary.TotalLines)
	}
	if summary.ErrorCount != 2 {
		t.Fatalf("expected 2 error lines, got %d", summary.ErrorCount)
	}
	if summary.WarnCount != 1 {
		t.Fatalf("expected 1 warn line, got %d", summary.WarnCount)
	}

	if entries[1].Level != model.LevelError || !strings.Contains(entries[1].Message, "connection refused") {
		t.Errorf("unexpected JSON parsed entry: %+v", entries[1])
	}
	if entries[2].Level != model.LevelError || entries[2].Source != "reflector.go:140" {
		t.Errorf("unexpected klog parsed entry: %+v", entries[2])
	}
	if entries[3].Level != model.LevelWarn || entries[3].Fields["event_reason"] != "BackOff" {
		t.Errorf("unexpected k8s event parsed entry: %+v", entries[3])
	}
}

func TestParseKubectlGetEventsTable(t *testing.T) {
	input := `LAST SEEN   TYPE      REASON             OBJECT        MESSAGE
2m          Warning   FailedScheduling   pod/api-1     0/3 nodes are available: Insufficient cpu.
90s         Normal    Scheduled          pod/api-1     Successfully assigned prod/api-1 to node-1
`
	entries, summary, err := Parse(strings.NewReader(input), "get_pod_events")
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}
	if summary.TotalLines != 3 || summary.WarnCount != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if entries[1].Fields["event_reason"] != "FailedScheduling" || !strings.Contains(entries[1].Message, "0/3 nodes are available") {
		t.Errorf("unexpected parsed kubectl get events row: %+v", entries[1])
	}
	if entries[2].Level != model.LevelInfo || entries[2].Fields["event_reason"] != "Scheduled" {
		t.Errorf("unexpected normal event row: %+v", entries[2])
	}
}

func TestParseTimestampedJSONLevel(t *testing.T) {
	in := `2026-12-08T10:02:50Z {"msg":"connection error recovered","level":"info"}`
	entries, _, err := Parse(strings.NewReader(in), "t")
	if err != nil || len(entries) != 1 {
		t.Fatalf("parse: %v %d", err, len(entries))
	}
	if entries[0].Level != model.LevelInfo || entries[0].Timestamp == nil {
		t.Fatalf("want info level with timestamp, got %v %v", entries[0].Level, entries[0].Timestamp)
	}
}

func TestHealthySummaryLinesAreNotErrors(t *testing.T) {
	for _, line := range []string{"batch complete, 0 failed", "validation: no errors found", "run finished with zero failures"} {
		entries, _, err := Parse(strings.NewReader(line), "t")
		if err != nil || len(entries) != 1 {
			t.Fatal(err)
		}
		if entries[0].Level == model.LevelError {
			t.Errorf("%q must not be an error", line)
		}
	}
	entries, _, _ := Parse(strings.NewReader("job failed with exit code 2"), "t")
	if entries[0].Level != model.LevelError {
		t.Error("a real failure must stay an error")
	}
}
