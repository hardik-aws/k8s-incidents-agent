package investigator

import (
	"context"
	"strings"
	"testing"

	"github.com/hardikshah/k8s-incidents-agent/internal/logs"
	"github.com/hardikshah/k8s-incidents-agent/internal/model"
	"github.com/hardikshah/k8s-incidents-agent/internal/tools"
)

type stubEnricher struct{}

func (s *stubEnricher) Name() string { return "stub-llm" }

func (s *stubEnricher) Enrich(_ context.Context, _ model.InvestigationReport, _ []string) (*EnrichmentResult, error) {
	return &EnrichmentResult{
		Summary:           "Synthesized summary from LLM",
		RootCauseAnalysis: "Refined RCA from LLM",
		ImmediateFixes:    []string{"Custom LLM fix"},
		PreventionSteps:   []string{"Custom LLM prevention"},
	}, nil
}

func TestInvestigateCausalOrderingOOMAndCrashLoop(t *testing.T) {
	raw := `2026-12-08T10:02:49Z FATAL runtime: out of memory: cannot allocate 67108864-byte block
2026-12-08T10:02:50Z ERROR State: Terminated, Reason: OOMKilled, Exit Code: 137
2026-12-08T10:02:55Z Warning  BackOff  2m  kubelet  Back-off restarting failed container
`
	entries, summary, err := logs.Parse(strings.NewReader(raw), "oom.log")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	agent := NewAgent(Options{
		Target: model.TargetContext{Namespace: "payments", Pod: "pay-123"},
	})
	rep := agent.Investigate(context.Background(), entries, summary)

	if len(rep.Findings) < 2 {
		t.Fatalf("expected at least 2 findings, got %d", len(rep.Findings))
	}
	if rep.Findings[0].ID != "K8S-OOM-001" {
		t.Fatalf("expected primary finding K8S-OOM-001, got %s", rep.Findings[0].ID)
	}
	if rep.Severity != model.SeverityCritical {
		t.Fatalf("expected CRITICAL severity, got %s", rep.Severity)
	}
	if len(rep.Evidence) == 0 {
		t.Fatal("expected supporting evidence")
	}
	joinedFixes := strings.Join(rep.ImmediateFixes, "\n")
	if !strings.Contains(joinedFixes, "pay-123") || !strings.Contains(joinedFixes, "payments") {
		t.Errorf("expected target pod/namespace placeholders to be substituted, got: %s", joinedFixes)
	}
}

func TestInvestigateDNSCausalChain(t *testing.T) {
	raw := `{"ts":"2026-12-08T11:10:03Z","level":"error","msg":"dial tcp: lookup postgres.db.svc.cluster.local on 10.96.0.10:53: no such host"}
{"ts":"2026-12-08T11:10:06Z","level":"error","msg":"Readiness probe failed: HTTP probe failed with statuscode: 503"}
2026-12-08T11:10:15Z Warning  BackOff  1m  kubelet  CrashLoopBackOff
`
	entries, summary, err := logs.Parse(strings.NewReader(raw), "dns.log")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	agent := NewAgent(Options{})
	rep := agent.Investigate(context.Background(), entries, summary)

	if rep.Findings[0].ID != "K8S-DNS-005" {
		t.Fatalf("expected DNS root cause first, got %s", rep.Findings[0].ID)
	}
	if len(rep.CausalChain) < 3 {
		t.Fatalf("expected multi-step causal chain, got %v", rep.CausalChain)
	}
}

func TestInvestigateFallbackAndEnricher(t *testing.T) {
	raw := `2026-12-08T12:00:00Z ERROR custom domain invariant failed: order_id=991
`
	entries, summary, err := logs.Parse(strings.NewReader(raw), "app.log")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	agent := NewAgent(Options{Enricher: &stubEnricher{}})
	rep := agent.Investigate(context.Background(), entries, summary)

	if rep.Findings[0].ID != "K8S-GEN-000" {
		t.Fatalf("expected fallback rule K8S-GEN-000, got %s", rep.Findings[0].ID)
	}
	if !strings.Contains(rep.InvestigatorMode, "stub-llm") {
		t.Errorf("expected hybrid mode with stub-llm, got %s", rep.InvestigatorMode)
	}
	if rep.RootCauseAnalysis != "Refined RCA from LLM" {
		t.Errorf("expected LLM RCA override, got %s", rep.RootCauseAnalysis)
	}
}

func TestInvestigatePodUsesGetPodLogsAndProbesPrevious(t *testing.T) {
	calls := 0
	tool := tools.NewGetPodLogsToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		calls++
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "--previous") {
			return "2026-12-08T10:02:50Z ERROR State: Terminated, Reason: OOMKilled, Exit Code: 137\n", "", nil
		}
		return "2026-12-08T10:03:00Z INFO starting container\n", "", nil
	})

	agent := NewAgent(Options{
		Tools: tools.NewRegistry(tool),
	})
	rep, err := agent.InvestigatePod(context.Background(), tools.GetPodLogsInput{
		Pod:       "pay-123",
		Namespace: "payments",
	})
	if err != nil {
		t.Fatalf("InvestigatePod() failed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 get_pod_logs calls (current + previous probe), got %d", calls)
	}
	if len(rep.ToolCalls) != 2 {
		t.Fatalf("expected 2 recorded tool calls, got %d", len(rep.ToolCalls))
	}
	if rep.Findings[0].ID != "K8S-OOM-001" {
		t.Fatalf("expected K8S-OOM-001 from previous container logs, got %s", rep.Findings[0].ID)
	}
}

func TestInvestigatePodUsesGetPodEventsWhenLogsUnavailable(t *testing.T) {
	logsTool := tools.NewGetPodLogsToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "", "Error from server (BadRequest): container \"app\" in pod \"img-1\" is waiting to start: ImagePullBackOff", context.DeadlineExceeded
	})
	eventsTool := tools.NewGetPodEventsToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return `LAST SEEN   TYPE      REASON      OBJECT      MESSAGE
2m          Warning   Failed      pod/img-1   Failed to pull image "ghcr.io/acme/app:missing": manifest unknown
1m          Warning   BackOff     pod/img-1   Back-off pulling image "ghcr.io/acme/app:missing" (ImagePullBackOff)
`, "", nil
	})

	agent := NewAgent(Options{
		Tools: tools.NewRegistry(logsTool, eventsTool),
	})
	rep, err := agent.InvestigatePod(context.Background(), tools.GetPodLogsInput{
		Pod:       "img-1",
		Namespace: "prod",
	})
	if err != nil {
		t.Fatalf("InvestigatePod() should succeed using get_pod_events when logs are unavailable: %v", err)
	}
	if rep.Findings[0].ID != "K8S-IMG-003" {
		t.Fatalf("expected K8S-IMG-003 from pod events, got %s", rep.Findings[0].ID)
	}
	foundEventsTool := false
	for _, tc := range rep.ToolCalls {
		if tc.Tool == "get_pod_events" && tc.Status == "ok" && tc.LinesRead == 3 {
			foundEventsTool = true
		}
	}
	if !foundEventsTool {
		t.Fatalf("expected get_pod_events tool call recorded, got: %+v", rep.ToolCalls)
	}
}

func TestInvestigatePodCapturesDeploymentHistory(t *testing.T) {
	logsTool := tools.NewGetPodLogsToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "2026-12-08T11:10:03Z ERROR panic: missing env DATABASE_URL\n", "", nil
	})
	historyTool := tools.NewGetDeploymentHistoryToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "get pod api-6d8f-1"):
			return "ReplicaSet/api-6d8f", "", nil
		case strings.Contains(joined, "get rs api-6d8f"):
			return "Deployment/api", "", nil
		case strings.Contains(joined, "rollout history deployment/api"):
			return "REVISION  CHANGE-CAUSE\n1  v1.0.0\n2  v1.0.1\n", "", nil
		default:
			return "NAME  REVISION  OWNER  IMAGES  CREATED\napi-6d8f  2  api  ghcr.io/acme/api:v1.0.1  2026-12-08T11:09:00Z\n", "", nil
		}
	})

	agent := NewAgent(Options{
		Tools: tools.NewRegistry(logsTool, historyTool),
	})
	rep, err := agent.InvestigatePod(context.Background(), tools.GetPodLogsInput{
		Pod:       "api-6d8f-1",
		Namespace: "prod",
	})
	if err != nil {
		t.Fatalf("InvestigatePod() failed: %v", err)
	}
	if !strings.Contains(rep.DeploymentHistory, "ghcr.io/acme/api:v1.0.1") {
		t.Fatalf("expected DeploymentHistory to include image version, got:\n%s", rep.DeploymentHistory)
	}
}

func TestInvestigatePodUsesGetNodeInfoForNodePressureAndNotReady(t *testing.T) {
	logsTool := tools.NewGetPodLogsToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "2026-12-08T18:06:50Z INFO cart-service serving normally\n", "", nil
	})
	nodeTool := tools.NewGetNodeInfoToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "spec.nodeName"):
			return "gke-prod-pool-1-node-04", "", nil
		case strings.Contains(joined, "get node gke-prod-pool-1-node-04"):
			return "NAME                      STATUS     ROLES    AGE   VERSION\ngke-prod-pool-1-node-04   NotReady   <none>   12d   v1.30.4\n", "", nil
		case strings.Contains(joined, "describe node gke-prod-pool-1-node-04"):
			return "Conditions:\n  MemoryPressure   True   KubeletHasMemoryPressure\n  DiskPressure     False  KubeletHasNoDiskPressure\n  Ready            Unknown  Kubelet stopped posting node status.\n", "", nil
		case strings.Contains(joined, "get events"):
			return "2m  Warning  NodeNotReady  node/gke-prod-pool-1-node-04  Node status is now: NodeNotReady\n", "", nil
		default:
			return "", "metrics unavailable", context.DeadlineExceeded
		}
	})

	agent := NewAgent(Options{
		Tools: tools.NewRegistry(logsTool, nodeTool),
	})
	rep, err := agent.InvestigatePod(context.Background(), tools.GetPodLogsInput{
		Pod:       "cart-service-1",
		Namespace: "checkout",
	})
	if err != nil {
		t.Fatalf("InvestigatePod() failed: %v", err)
	}
	if !strings.Contains(rep.NodeInfo, "gke-prod-pool-1-node-04") || !strings.Contains(rep.NodeInfo, "MemoryPressure   True") {
		t.Fatalf("expected NodeInfo populated, got:\n%s", rep.NodeInfo)
	}
	if rep.Findings[0].ID != "K8S-NODE-012" {
		t.Fatalf("expected K8S-NODE-012 primary finding from NotReady node, got %s (%v)", rep.Findings[0].ID, rep.CausalChain)
	}
}

const crashPodJSON = `{"metadata":{"name":"api-1","namespace":"prod"},
"spec":{"nodeName":"n1","containers":[{"name":"app","resources":{"limits":{"memory":"256Mi"}}},{"name":"sidecar"}]},
"status":{"phase":"Running","conditions":[{"type":"Ready","status":"False","reason":"ContainersNotReady","message":"x"}],
"containerStatuses":[
{"name":"app","ready":false,"restartCount":5,"state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137,"finishedAt":"2026-12-08T10:02:50Z"}}},
{"name":"sidecar","ready":true,"restartCount":0,"state":{"running":{"startedAt":"2026-12-08T10:00:00Z"}}}]}}`

func TestInvestigatePodUsesPodStatusAndPerContainerLogs(t *testing.T) {
	var logContainers []string
	runner := func(_ context.Context, _ string, args ...string) (string, string, error) {
		switch args[0] {
		case "get":
			if args[1] == "pod" {
				return crashPodJSON, "", nil
			}
			return "", "", nil
		case "logs":
			for i, a := range args {
				if a == "-c" {
					logContainers = append(logContainers, args[i+1])
				}
			}
			return "2026-12-08T10:02:49Z INFO starting\n", "", nil
		}
		return "", "unsupported", context.Canceled
	}
	reg := tools.NewRegistry(tools.NewGetPodStatusToolWithRunner(runner), tools.NewGetPodLogsToolWithRunner(runner))
	rep, err := NewAgent(Options{Tools: reg}).InvestigatePod(context.Background(), tools.GetPodLogsInput{Pod: "api-1", Namespace: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Findings[0].ID != "K8S-OOM-001" {
		t.Fatalf("pod status should surface OOMKilled even with clean logs, got %s", rep.Findings[0].ID)
	}
	if rep.PodStatus == "" {
		t.Fatal("report missing pod status")
	}
	if len(logContainers) == 0 || logContainers[0] != "app" {
		t.Fatalf("expected logs fetched for unhealthy container app, got %v", logContainers)
	}
	for _, c := range logContainers {
		if c == "sidecar" {
			t.Fatalf("healthy sidecar should not be fetched: %v", logContainers)
		}
	}
}

// Eval gate: logs with no failure signal must not produce a failure finding.
func TestHealthyLogsProduceNoFailureFinding(t *testing.T) {
	cases := map[string]string{
		"plain info":     "2026-12-08T10:00:00Z INFO server listening on :8080\n2026-12-08T10:00:01Z INFO GET /healthz 200\n",
		"json info":      `2026-12-08T10:00:00Z {"level":"info","msg":"0 failed jobs, retry count 0"}` + "\n",
		"debug mentions": "2026-12-08T10:00:00Z DEBUG cache hit ratio 0.98\n",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			entries, summary, err := logs.Parse(strings.NewReader(raw), "healthy")
			if err != nil {
				t.Fatal(err)
			}
			rep := NewAgent(Options{}).Investigate(context.Background(), entries, summary)
			if rep.Findings[0].ID != "K8S-OK-000" {
				t.Fatalf("want K8S-OK-000 for healthy logs, got %s: %s", rep.Findings[0].ID, rep.RootCauseAnalysis)
			}
		})
	}
}

func TestEarliestEvidenceTiebreak(t *testing.T) {
	mk := func(id, ts string) model.Finding {
		return model.Finding{ID: id, Evidence: []model.Evidence{{Timestamp: ts}}}
	}
	f := []model.Finding{mk("late", "2026-12-08T10:05:00Z"), mk("early", "2026-12-08T10:01:00Z")}
	sortFindingsByCausalOrder(f, map[string]int{"late": 50, "early": 50})
	if f[0].ID != "early" {
		t.Fatalf("expected earliest signal first, got %s", f[0].ID)
	}
}

type failingEnricher struct{}

func (failingEnricher) Name() string { return "fail" }
func (failingEnricher) Enrich(context.Context, model.InvestigationReport, []string) (*EnrichmentResult, error) {
	return nil, context.DeadlineExceeded
}

func TestEnrichmentFailureIsRecordedInReport(t *testing.T) {
	entries, summary, _ := logs.Parse(strings.NewReader("2026-12-08T10:00:00Z ERROR OOMKilled"), "t")
	rep := NewAgent(Options{Enricher: failingEnricher{}}).Investigate(context.Background(), entries, summary)
	if rep.LLMError == "" || rep.InvestigatorMode != "deterministic-rules" {
		t.Fatalf("expected recorded llm error and rules mode, got %q %q", rep.LLMError, rep.InvestigatorMode)
	}
}
