package app

import (
	"context"
	"encoding/json"
	"google.golang.org/adk/v2/tool"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hardikshah/k8s-incidents-agent/internal/tools"
)

func TestInvestigatePodAndGenerateReportWritesHTML(t *testing.T) {
	logsTool := tools.NewGetPodLogsToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "2026-12-08T11:10:03Z ERROR dial tcp: lookup postgres.db.svc.cluster.local on 10.96.0.10:53: no such host\n2026-12-08T11:10:15Z ERROR CrashLoopBackOff\n", "", nil
	})
	eventsTool := tools.NewGetPodEventsToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "1m  Warning  Unhealthy  pod/orders-api  Readiness probe failed: HTTP probe failed with statuscode: 503\n", "", nil
	})
	historyTool := tools.NewGetDeploymentHistoryToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "REVISION  CHANGE-CAUSE\n1  v1.4.0\n2  v1.4.1\n", "", nil
	})
	nodeTool := tools.NewGetNodeInfoToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "spec.nodeName") {
			return "node-01", "", nil
		}
		if strings.Contains(joined, "get node node-01") {
			return "NAME      STATUS   ROLES    AGE   VERSION\nnode-01   Ready    <none>   5d    v1.30.3\n", "", nil
		}
		return "Conditions:\n  MemoryPressure   False\n  Ready            True\n", "", nil
	})

	newToolRegistryOverride = tools.NewRegistry(logsTool, eventsTool, historyTool, nodeTool)
	t.Cleanup(func() { newToolRegistryOverride = nil })

	htmlPath := filepath.Join(useTempReportsDir(t), "report.html")
	res, err := InvestigatePodAndGenerateReport(nil, InvestigatePodArgs{
		Pod:            "orders-api",
		Namespace:      "prod",
		Deployment:     "orders-api",
		HTMLOutputPath: htmlPath,
	})
	if err != nil {
		t.Fatalf("InvestigatePodAndGenerateReport() failed: %v", err)
	}

	if res.Severity != "HIGH" {
		t.Errorf("expected HIGH severity, got %q", res.Severity)
	}
	if !strings.Contains(res.MarkdownReport, "Root Cause Analysis (RCA)") {
		t.Errorf("markdown report missing RCA section:\n%s", res.MarkdownReport)
	}

	htmlBytes, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatalf("failed to read generated HTML report: %v", err)
	}
	htmlStr := string(htmlBytes)
	for _, want := range []string{"<!DOCTYPE html>", "DNS / CoreDNS Service Discovery Failure", "Supporting Evidence", "get_pod_logs"} {
		if !strings.Contains(htmlStr, want) {
			t.Errorf("HTML report missing %q", want)
		}
	}
}

func TestGenerateHTMLReportStandalone(t *testing.T) {
	outPath := filepath.Join(useTempReportsDir(t), "custom.html")
	res, err := GenerateHTMLReport(nil, GenerateHTMLReportArgs{
		Pod:               "api-1",
		Namespace:         "payments",
		IncidentTitle:     "OOMKilled",
		Severity:          "CRITICAL",
		RootCauseAnalysis: "Container memory exceeded 512Mi.",
		SupportingLines:   []string{"2026-12-08T10:02:50Z ERROR OOMKilled"},
		ImmediateFixes:    []string{"Increase memory limit to 1Gi"},
		PreventionSteps:   []string{"Set GOMEMLIMIT"},
		OutputPath:        outPath,
	})
	if err != nil {
		t.Fatalf("GenerateHTMLReport() failed: %v", err)
	}
	if res.HTMLReportPath != outPath {
		t.Fatalf("unexpected HTMLReportPath: %q", res.HTMLReportPath)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read custom HTML report: %v", err)
	}
	if !strings.Contains(string(data), "Container memory exceeded 512Mi.") {
		t.Errorf("expected RCA in generated HTML")
	}
}

func TestGetNodeInfoADKHandler(t *testing.T) {
	nodeTool := tools.NewGetNodeInfoToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "get node node-99") {
			return "NAME      STATUS     ROLES    AGE   VERSION\nnode-99   NotReady   <none>   9d    v1.30.3\n", "", nil
		}
		return "Conditions:\n  Ready   Unknown   Kubelet stopped posting node status.\n", "", nil
	})
	newToolRegistryOverride = tools.NewRegistry(nodeTool)
	t.Cleanup(func() { newToolRegistryOverride = nil })

	res, err := GetNodeInfo(nil, GetNodeInfoArgs{Node: "node-99"})
	if err != nil {
		t.Fatalf("GetNodeInfo() failed: %v", err)
	}
	if !strings.Contains(res.Output, "NotReady") || !strings.Contains(res.Output, "Kubelet stopped posting node status") {
		t.Errorf("unexpected GetNodeInfo output:\n%s", res.Output)
	}
}

func TestEvalDatasetAndSyntheticFixtures(t *testing.T) {
	datasetPath := filepath.Join("..", "eval", "datasets", "basic-dataset.json")
	raw, err := os.ReadFile(datasetPath)
	if err != nil {
		t.Fatalf("read dataset %s: %v", datasetPath, err)
	}

	var parsed struct {
		EvalCases []struct {
			EvalCaseID string `json:"eval_case_id"`
			Prompt     struct {
				Role  string              `json:"role"`
				Parts []map[string]string `json:"parts"`
			} `json:"prompt"`
			Reference struct {
				Response struct {
					Role  string              `json:"role"`
					Parts []map[string]string `json:"parts"`
				} `json:"response"`
			} `json:"reference"`
			RubricGroups map[string]any `json:"rubric_groups"`
		} `json:"eval_cases"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("parse dataset json: %v", err)
	}
	if len(parsed.EvalCases) != 10 {
		t.Fatalf("expected 10 eval cases, got %d", len(parsed.EvalCases))
	}
	for i, c := range parsed.EvalCases {
		if c.EvalCaseID == "" || c.Prompt.Role != "user" || len(c.Prompt.Parts) == 0 || c.Prompt.Parts[0]["text"] == "" {
			t.Fatalf("invalid prompt in eval case %d (%s)", i, c.EvalCaseID)
		}
		if c.Reference.Response.Role != "model" || len(c.Reference.Response.Parts) == 0 {
			t.Fatalf("missing reference response in eval case %s", c.EvalCaseID)
		}
		if len(c.RubricGroups) != 1 {
			t.Fatalf("expected 1 rubric group in eval case %s, got %d", c.EvalCaseID, len(c.RubricGroups))
		}
	}

	fixturesDir := filepath.Join("..", "eval", "fixtures")
	t.Setenv("K8S_FIXTURES_DIR", fixturesDir)

	cases := []struct {
		namespace  string
		pod        string
		deployment string
		wantRuleID string
	}{
		{"payments", "payment-processor-7d9c8b-x9k2m", "payment-processor", "K8S-OOM-001"},
		{"prod", "orders-api-6d8f9c-xk2lp", "orders-api", "K8S-DNS-005"},
		{"prod", "checkout-6b5f8-abc12", "checkout", "K8S-IMG-003"},
		{"identity", "auth-service-5f7d9c-m4n8p", "auth-service", "K8S-CFG-002"},
		{"observability", "metrics-collector-8c4b2d-q7w9e", "metrics-collector", "K8S-RBAC-004"},
		{"warehouse", "inventory-sync-7b6f4a-z2x5c", "inventory-sync", "K8S-DEP-006"},
		{"data", "analytics-worker-9f8e7d-k1j2h", "analytics-worker", "K8S-STG-008"},
		{"ml", "ml-inference-4c3b2a-r6t5y", "ml-inference", "K8S-SCH-009"},
		{"edge", "webhook-gateway-6a7b8c-v3n4m", "webhook-gateway", "K8S-TLS-007"},
	}

	outDir := t.TempDir()
	old := reportsDir
	reportsDir = outDir
	t.Cleanup(func() { reportsDir = old })
	for _, tc := range cases {
		t.Run(tc.pod, func(t *testing.T) {
			htmlPath := filepath.Join(outDir, tc.pod+".html")
			res, err := InvestigatePodAndGenerateReport(nil, InvestigatePodArgs{
				Pod:            tc.pod,
				Namespace:      tc.namespace,
				Deployment:     tc.deployment,
				HTMLOutputPath: htmlPath,
			})
			if err != nil {
				t.Fatalf("InvestigatePodAndGenerateReport(%s) failed: %v", tc.pod, err)
			}
			if !strings.Contains(res.MarkdownReport, tc.wantRuleID) {
				t.Errorf("expected primary rule %s in report for %s:\n%s", tc.wantRuleID, tc.pod, res.MarkdownReport)
			}
			if _, err := os.Stat(htmlPath); err != nil {
				t.Errorf("expected HTML report file %s: %v", htmlPath, err)
			}
		})
	}
}

func useTempReportsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := reportsDir
	reportsDir = dir
	t.Cleanup(func() { reportsDir = old })
	return dir
}

func TestReportPathConfinedToReportsDir(t *testing.T) {
	dir := useTempReportsDir(t)
	got := resolveHTMLPath("/etc/../Users/x/.zshrc", "ns", "pod")
	if filepath.Dir(got) != dir {
		t.Fatalf("path escaped reports dir: %q", got)
	}
}

func TestSanitizeModelArgs(t *testing.T) {
	out, err := tools.SanitizeModelArgs([]byte(`{"pod":"p","kubeconfig":"/tmp/x","context":"c"}`))
	if err != nil || strings.Contains(string(out), "kubeconfig") || strings.Contains(string(out), "context") {
		t.Fatalf("not sanitized: %s %v", out, err)
	}
	if _, err := tools.SanitizeModelArgs([]byte(`{"pod":"--all-containers"}`)); err == nil {
		t.Fatal("expected flag-like pod to be rejected")
	}
}

func TestApplyRequested(t *testing.T) {
	if !applyRequested(tools.DeletePodInput{Pod: "p", Namespace: "n", Apply: true}) {
		t.Fatal("apply=true must require confirmation")
	}
	if applyRequested(tools.DeletePodInput{Pod: "p", Namespace: "n"}) {
		t.Fatal("dry run must not require confirmation")
	}
}

func TestWriteToolsRegisterWithConfirmation(t *testing.T) {
	t.Setenv("K8S_AGENT_WRITE_NAMESPACES", "prod")
	for name, build := range map[string]func(string) (tool.Tool, error){
		"delete_pod":         registryTool[tools.DeletePodInput],
		"scale_deployment":   registryTool[tools.ScaleDeploymentInput],
		"check_dns":          registryTool[tools.CheckDNSInput],
		"cordon_node":        registryTool[tools.NodeInput],
		"restart_deployment": registryTool[tools.RestartDeploymentInput],
	} {
		got, err := build(name)
		if err != nil || got == nil {
			t.Fatalf("%s: tool=%v err=%v", name, got, err)
		}
	}
}
