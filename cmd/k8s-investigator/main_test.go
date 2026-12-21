package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hardikshah/k8s-incidents-agent/internal/tools"
)

func TestCLIRunUsesGetPodLogsAndGetPodEventsTools(t *testing.T) {
	logsTool := tools.NewGetPodLogsToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "logs orders-api -n prod") {
			t.Fatalf("unexpected kubectl logs args: %v", args)
		}
		return `2026-12-08T11:10:03Z ERROR dial tcp: lookup postgres.db.svc.cluster.local on 10.96.0.10:53: no such host
2026-12-08T11:10:15Z ERROR CrashLoopBackOff
`, "", nil
	})
	eventsTool := tools.NewGetPodEventsToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "get events -n prod") {
			t.Fatalf("unexpected kubectl get events args: %v", args)
		}
		return "1m  Warning  Unhealthy  pod/orders-api  Readiness probe failed: HTTP probe failed with statuscode: 503\n", "", nil
	})
	historyTool := tools.NewGetDeploymentHistoryToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "rollout history deployment/orders-api") {
			return "REVISION  CHANGE-CAUSE\n1  v1.4.0\n2  v1.4.1\n", "", nil
		}
		return "NAME  REVISION  OWNER  IMAGES  CREATED\norders-api-abc  2  orders-api  ghcr.io/acme/orders:v1.4.1  2026-12-08T11:05:00Z\n", "", nil
	})
	nodeTool := tools.NewGetNodeInfoToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "spec.nodeName"):
			return "node-prod-01", "", nil
		case strings.Contains(joined, "get node node-prod-01"):
			return "NAME           STATUS   ROLES    AGE   VERSION\nnode-prod-01   Ready    <none>   10d   v1.30.3\n", "", nil
		case strings.Contains(joined, "describe node node-prod-01"):
			return "Conditions:\n  MemoryPressure   False\n  DiskPressure     False\n  Ready            True\n", "", nil
		default:
			return "", "", nil
		}
	})

	var out bytes.Buffer
	htmlOutPath := filepath.Join(t.TempDir(), "nested", "orders-report.html")
	err := runWithRegistry(
		[]string{"--provider", "none", "--namespace", "prod", "--pod", "orders-api", "--deployment", "orders-api", "--html-out", htmlOutPath},
		strings.NewReader(""),
		&out,
		tools.NewRegistry(logsTool, eventsTool, historyTool, nodeTool),
	)
	if err != nil {
		t.Fatalf("runWithRegistry() failed: %v", err)
	}

	got := out.String()
	for _, expected := range []string{"Tools Invoked", "get_pod_logs", "get_pod_events", "get_deployment_history", "get_node_info", "Node Diagnostics", "node-prod-01", "Recent Deployment & Version Changes", "ghcr.io/acme/orders:v1.4.1", "K8S-DNS-005", "K8S-PRB-010", "Root Cause Analysis (RCA)", "Supporting Evidence", "Immediate Fix", "Prevention for Next Time"} {
		if !strings.Contains(got, expected) {
			t.Errorf("CLI output missing %q\nOutput:\n%s", expected, got)
		}
	}

	htmlBytes, err := os.ReadFile(htmlOutPath)
	if err != nil {
		t.Fatalf("failed to read --html-out file: %v", err)
	}
	if !strings.Contains(string(htmlBytes), "<!DOCTYPE html>") || !strings.Contains(string(htmlBytes), "DNS / CoreDNS Service Discovery Failure") {
		t.Errorf("unexpected HTML report contents:\n%s", string(htmlBytes))
	}
}

func TestCLIRunFromStdin(t *testing.T) {
	input := `2026-12-08T12:00:05Z Warning  Failed  2m  kubelet  Failed to pull image "ghcr.io/acme/app:bad": manifest unknown
2026-12-08T12:00:18Z Warning  Failed  1m  kubelet  Error: ImagePullBackOff
`
	var out bytes.Buffer
	err := run([]string{"--provider", "none", "--input", "-", "--namespace", "prod", "--pod", "app-1", "--format", "markdown"}, strings.NewReader(input), &out)
	if err != nil {
		t.Fatalf("run() failed: %v", err)
	}

	got := out.String()
	for _, expected := range []string{"ImagePullBackOff", "Root Cause Analysis (RCA)", "Supporting Evidence", "Immediate Fix", "Prevention for Next Time", "app-1"} {
		if !strings.Contains(got, expected) {
			t.Errorf("CLI output missing %q\nOutput:\n%s", expected, got)
		}
	}
}
