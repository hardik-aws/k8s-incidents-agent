package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hardikshah/k8s-incidents-agent/internal/model"
)

func TestFormatMarkdownHTMLAndJSON(t *testing.T) {
	rep := model.InvestigationReport{
		IncidentTitle:     "Container OOMKilled (Memory Exhaustion)",
		GeneratedAt:       time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
		InvestigatorMode:  "deterministic-rules",
		Severity:          model.SeverityCritical,
		Confidence:        0.96,
		Target:            model.TargetContext{Namespace: "prod", Pod: "api-1", Deployment: "api"},
		LogSummary:        model.LogSummary{TotalLines: 10, FatalCount: 1, ErrorCount: 2},
		RootCauseAnalysis: "Memory limit exceeded in `api-1`.",
		CausalChain:       []string{"OOMKilled", "CrashLoopBackOff"},
		DeploymentHistory: "Workload: deployment/api\nREVISION 2: ghcr.io/acme/api:v1.2.0",
		ToolCalls: []model.ToolCallRecord{
			{Tool: "get_pod_logs", Status: "ok", LinesRead: 10, Arguments: `{"pod":"api-1"}`, Note: "primary"},
		},
		Findings: []model.Finding{
			{ID: "K8S-OOM-001", Title: "Container OOMKilled (Memory Exhaustion)", Severity: model.SeverityCritical, Confidence: 0.96, MatchCount: 2, Summary: "OOM"},
		},
		Evidence: []model.Evidence{
			{RuleID: "K8S-OOM-001", LineNumber: 4, Level: model.LevelFatal, Excerpt: `{"msg":"OOMKilled <script>alert(1)</script>"}`, Reason: "OOMKilled"},
		},
		ImmediateFixes:    []string{"Increase memory limit: `kubectl describe pod api-1 -n prod`"},
		VerificationSteps: []string{"Watch pod restarts"},
		PreventionSteps:   []string{"Add memory alert"},
	}

	md, err := Format(rep, "markdown")
	if err != nil {
		t.Fatalf("Format(markdown) failed: %v", err)
	}
	for _, want := range []string{"Root Cause Analysis (RCA)", "Supporting Evidence", "Immediate Fix", "Prevention for Next Time", "Recent Deployment & Version Changes", "Tools Invoked", "Line 4"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q", want)
		}
	}

	htmlOut, err := Format(rep, "html")
	if err != nil {
		t.Fatalf("Format(html) failed: %v", err)
	}
	for _, want := range []string{"<!DOCTYPE html>", "Kubernetes Incident Investigation Report", "sev-critical", "Root Cause Analysis (RCA)", "Supporting Evidence", "<code class=\"inline-cmd\">kubectl describe pod api-1 -n prod</code>", "Recent Deployment &amp; Version Changes", "get_pod_logs"} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("html missing %q", want)
		}
	}
	if strings.Contains(htmlOut, "<script>alert(1)</script>") {
		t.Fatal("expected HTML template to escape raw script tag inside excerpt")
	}

	js, err := Format(rep, "json")
	if err != nil {
		t.Fatalf("Format(json) failed: %v", err)
	}
	var decoded model.InvestigationReport
	if err := json.Unmarshal([]byte(js), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if decoded.IncidentTitle != rep.IncidentTitle {
		t.Errorf("decoded title mismatch: %q", decoded.IncidentTitle)
	}
}
