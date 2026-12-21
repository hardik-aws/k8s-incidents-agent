package investigator

import (
	"context"
	"strings"
	"testing"

	"github.com/hardikshah/k8s-incidents-agent/internal/tools"
)

// Deterministic eval over eval/fixtures: each case must name the right root-cause rule first
// and carry evidence and a fix. Runs offline, no model, no cluster.
type evalCase struct {
	ns, pod, wantRoot string
	wantInRCA         []string // lower-case substrings the RCA must mention
}

var evalCases = []evalCase{
	{"payments", "payment-processor-7d9c8b-x9k2m", "K8S-OOM-001", []string{"oom", "memory"}},
	{"prod", "orders-api-6d8f9c-xk2lp", "K8S-DNS-005", []string{"dns"}},
	{"prod", "checkout-6b5f8-abc12", "K8S-IMG-003", []string{"image"}},
	{"identity", "auth-service-5f7d9c-m4n8p", "K8S-CFG-002", []string{"secret"}},
	{"observability", "metrics-collector-8c4b2d-q7w9e", "K8S-RBAC-004", []string{"forbidden", "rbac"}},
	{"warehouse", "inventory-sync-7b6f4a-z2x5c", "K8S-DEP-006", []string{"connection"}},
	{"data", "analytics-worker-9f8e7d-k1j2h", "K8S-STG-008", []string{"multi-attach", "volume"}},
	{"ml", "ml-inference-4c3b2a-r6t5y", "K8S-SCH-009", []string{"schedul"}},
	{"edge", "webhook-gateway-6a7b8c-v3n4m", "K8S-TLS-007", []string{"certificate", "x509"}},
	{"infra", "batch-runner-5d4c7-n8k2p", "K8S-NODE-012", []string{"node"}},
	{"web", "frontend-7c9d5-p2q8w", "K8S-PRB-010", []string{"probe"}},
	{"core", "ledger-worker-6f7b9-t4v1x", "K8S-CLB-011", []string{"crash", "panic"}},
	// Mixed symptoms: the root cause must outrank the probe failures and CrashLoopBackOff it causes.
	{"payments", "billing-api-6c8d7-w5z9k", "K8S-OOM-001", []string{"oom", "memory"}},
	{"prod", "search-svc-5b6c4-h7j3d", "K8S-DNS-005", []string{"dns"}},
	{"prod", "report-api-77d8c-b2m6n", "K8S-DEP-006", []string{"connection"}},
	{"prod", "notify-svc-8f9a2-c3d4e", "K8S-CFG-002", []string{"configmap", "config"}},
	// Failure classes that need their own rule.
	{"batch", "spool-writer-6d5e8-r9s1t", "K8S-EVT-013", []string{"evict", "disk", "ephemeral"}},
	{"shop", "cart-svc-7a8b9-d1e2f", "K8S-QTA-014", []string{"quota"}},
	{"files", "uploader-5c4d3-g5h6j", "K8S-FS-015", []string{"read-only"}},
	{"jobs", "etl-init-6b7c8-k3l4m", "K8S-DNS-005", []string{"dns", "resolve", "address"}},
}

func TestFixtureEval(t *testing.T) {
	reg := tools.NewFixtureRegistry("../../eval/fixtures")
	passed := 0
	defer func() { t.Logf("eval score: top-1 root cause %d/%d", passed, len(evalCases)) }()
	for _, c := range evalCases {
		t.Run(c.pod, func(t *testing.T) {
			agent := NewAgent(Options{Tools: reg})
			failedBefore := t.Failed()
			defer func() {
				if !failedBefore && !t.Failed() {
					passed++
				}
			}()
			rep, err := agent.InvestigatePod(context.Background(), tools.GetPodLogsInput{Pod: c.pod, Namespace: c.ns})
			if err != nil {
				t.Fatalf("investigate: %v", err)
			}
			if len(rep.Findings) == 0 {
				t.Fatalf("no findings; rca=%q", rep.RootCauseAnalysis)
			}
			var ids []string
			for _, f := range rep.Findings {
				ids = append(ids, f.ID)
			}
			if rep.Findings[0].ID != c.wantRoot {
				t.Errorf("root cause = %s, want %s (all: %v)", rep.Findings[0].ID, c.wantRoot, ids)
			}
			rca := strings.ToLower(rep.RootCauseAnalysis)
			ok := false
			for _, w := range c.wantInRCA {
				ok = ok || strings.Contains(rca, w)
			}
			if !ok {
				t.Errorf("RCA mentions none of %v: %q", c.wantInRCA, rep.RootCauseAnalysis)
			}
			if len(rep.Evidence) == 0 || len(rep.ImmediateFixes) == 0 || len(rep.VerificationSteps) == 0 || len(rep.PreventionSteps) == 0 {
				t.Errorf("missing evidence/fix/verify/prevent: %d/%d/%d/%d", len(rep.Evidence), len(rep.ImmediateFixes), len(rep.VerificationSteps), len(rep.PreventionSteps))
			}
			for _, s := range rep.ImmediateFixes {
				if strings.Contains(s, "<") && strings.Contains(s, ">") && !strings.Contains(s, "<pod>") {
					// unresolved placeholders other than known ones would reach the user
					if strings.Contains(s, "<namespace>") || strings.Contains(s, "<deployment>") {
						t.Errorf("unresolved placeholder in fix: %q", s)
					}
				}
			}
		})
	}
}

// Every rule needs at least one eval case, so a new rule cannot ship unmeasured.
func TestEveryRuleHasEvalCase(t *testing.T) {
	covered := map[string]bool{}
	for _, c := range evalCases {
		covered[c.wantRoot] = true
	}
	for _, r := range defaultRules() {
		if !covered[r.ID] {
			t.Errorf("rule %s has no case in evalCases", r.ID)
		}
	}
}
