package tools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestGetPodLogsToolBuildsArgsAndExecutesViaRegistry(t *testing.T) {
	var gotName string
	var gotArgs []string

	tool := NewGetPodLogsToolWithRunner(func(_ context.Context, name string, args ...string) (string, string, error) {
		gotName = name
		gotArgs = append([]string(nil), args...)
		return "2026-12-08T10:00:00Z ERROR boom\n", "", nil
	})

	reg := NewRegistry(tool)
	rawArgs, _ := json.Marshal(GetPodLogsInput{
		Pod:        "api-1",
		Namespace:  "prod",
		Container:  "web",
		Previous:   true,
		TailLines:  200,
		Since:      "30m",
		Timestamps: true,
		Kubeconfig: "/tmp/kc",
		Context:    "staging",
	})

	out, err := reg.Execute(context.Background(), "get_pod_logs", rawArgs)
	if err != nil {
		t.Fatalf("Execute() failed: %v", err)
	}
	if !strings.Contains(out, "ERROR boom") {
		t.Errorf("unexpected stdout: %q", out)
	}
	if gotName != "kubectl" {
		t.Fatalf("expected kubectl binary, got %q", gotName)
	}
	wantArgs := []string{
		"logs", "api-1",
		"-n", "prod",
		"-c", "web",
		"--previous",
		"--tail=200",
		"--since=30m",
		"--timestamps",
		"--kubeconfig=/tmp/kc",
		"--context=staging",
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("kubectl args mismatch:\ngot:  %v\nwant: %v", gotArgs, wantArgs)
	}
}

func TestGetPodLogsValidationAndErrors(t *testing.T) {
	tool := NewGetPodLogsToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "", "Error from server (NotFound): pods \"missing\" not found", errors.New("exit status 1")
	})

	if _, err := tool.Fetch(context.Background(), GetPodLogsInput{}); err == nil {
		t.Fatal("expected error when pod name is empty")
	}

	_, err := tool.Fetch(context.Background(), GetPodLogsInput{Pod: "missing", Namespace: "default"})
	if err == nil || !strings.Contains(err.Error(), "NotFound") {
		t.Fatalf("expected stderr context in error, got: %v", err)
	}
}
