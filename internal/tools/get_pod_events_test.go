package tools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestGetPodEventsToolBuildsArgsAndExecutesViaRegistry(t *testing.T) {
	var gotName string
	var gotArgs []string

	tool := NewGetPodEventsToolWithRunner(func(_ context.Context, name string, args ...string) (string, string, error) {
		gotName = name
		gotArgs = append([]string(nil), args...)
		return "2m   Warning   FailedScheduling   pod/api-1   0/3 nodes are available: Insufficient cpu.\n", "", nil
	})

	reg := NewRegistry(tool)
	rawArgs, _ := json.Marshal(GetPodEventsInput{
		Pod:        "api-1",
		Namespace:  "prod",
		Kubeconfig: "/tmp/kc",
		Context:    "staging",
	})

	out, err := reg.Execute(context.Background(), "get_pod_events", rawArgs)
	if err != nil {
		t.Fatalf("Execute() failed: %v", err)
	}
	if !strings.Contains(out, "FailedScheduling") {
		t.Errorf("unexpected stdout: %q", out)
	}
	if gotName != "kubectl" {
		t.Fatalf("expected kubectl binary, got %q", gotName)
	}
	wantArgs := []string{
		"get", "events",
		"-n", "prod",
		"--field-selector=involvedObject.name=api-1",
		"--sort-by=.lastTimestamp",
		"--kubeconfig=/tmp/kc",
		"--context=staging",
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("kubectl args mismatch:\ngot:  %v\nwant: %v", gotArgs, wantArgs)
	}
}

func TestGetPodEventsValidationAndErrors(t *testing.T) {
	tool := NewGetPodEventsToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "", "Error from server (Forbidden): events is forbidden", errors.New("exit status 1")
	})

	if _, err := tool.Fetch(context.Background(), GetPodEventsInput{}); err == nil {
		t.Fatal("expected error when pod and field_selector are empty")
	}

	_, err := tool.Fetch(context.Background(), GetPodEventsInput{Pod: "api-1", Namespace: "prod"})
	if err == nil || !strings.Contains(err.Error(), "Forbidden") {
		t.Fatalf("expected stderr context in error, got: %v", err)
	}
}
