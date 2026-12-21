package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestGetDeploymentHistoryResolvesOwnerFromPodAndShowsVersions(t *testing.T) {
	var seenCmds []string

	tool := NewGetDeploymentHistoryToolWithRunner(func(_ context.Context, name string, args ...string) (string, string, error) {
		cmd := name + " " + strings.Join(args, " ")
		seenCmds = append(seenCmds, cmd)

		switch {
		case strings.Contains(cmd, "get pod orders-api-6d8f9c-xk2lp"):
			return "ReplicaSet/orders-api-6d8f9c", "", nil
		case strings.Contains(cmd, "get rs orders-api-6d8f9c"):
			return "Deployment/orders-api", "", nil
		case strings.Contains(cmd, "rollout history deployment/orders-api"):
			return `deployment.apps/orders-api
REVISION  CHANGE-CAUSE
1         Initial deploy v1.4.0
2         Bump image to v1.4.1 (enable strict DNS lookup)
`, "", nil
		case strings.Contains(cmd, "get rs --sort-by=.metadata.creationTimestamp"):
			return `NAME                REVISION   OWNER        IMAGES                              CREATED
orders-api-5a1b2c   1          orders-api   ghcr.io/acme/orders-api:v1.4.0      2026-12-08T08:00:00Z
orders-api-6d8f9c   2          orders-api   ghcr.io/acme/orders-api:v1.4.1      2026-12-08T11:05:00Z
other-app-9z8y7x    4          other-app    ghcr.io/acme/other:v2.0.0           2026-12-08T09:00:00Z
`, "", nil
		default:
			return "", "unexpected command", errors.New("unexpected")
		}
	})

	reg := NewRegistry(tool)
	rawArgs, _ := json.Marshal(GetDeploymentHistoryInput{
		Pod:       "orders-api-6d8f9c-xk2lp",
		Namespace: "prod",
	})

	out, err := reg.Execute(context.Background(), "get_deployment_history", rawArgs)
	if err != nil {
		t.Fatalf("Execute() failed: %v", err)
	}

	for _, want := range []string{
		"Workload: deployment/orders-api",
		"Bump image to v1.4.1",
		"ghcr.io/acme/orders-api:v1.4.0",
		"ghcr.io/acme/orders-api:v1.4.1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\nOutput:\n%s", want, out)
		}
	}
	if strings.Contains(out, "other-app") {
		t.Errorf("expected ReplicaSets from unrelated deployments to be filtered out:\n%s", out)
	}
	if len(seenCmds) != 4 {
		t.Errorf("expected 4 kubectl invocations, got %d: %v", len(seenCmds), seenCmds)
	}
}

func TestGetDeploymentHistoryDirectDeploymentAndValidation(t *testing.T) {
	tool := NewGetDeploymentHistoryToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "rollout history deployment/checkout --revision=3 -n prod") {
			return "Pod Template:\n  Containers:\n   checkout:\n    Image: ghcr.io/acme/checkout:v9.9.9\n", "", nil
		}
		return "", "not found", errors.New("exit status 1")
	})

	if _, err := tool.Fetch(context.Background(), GetDeploymentHistoryInput{}); err == nil {
		t.Fatal("expected error when both deployment and pod are empty")
	}

	out, err := tool.Fetch(context.Background(), GetDeploymentHistoryInput{
		Deployment: "checkout",
		Namespace:  "prod",
		Revision:   3,
	})
	if err != nil {
		t.Fatalf("Fetch() failed: %v", err)
	}
	if !strings.Contains(out, "ghcr.io/acme/checkout:v9.9.9") {
		t.Errorf("expected revision template image in output, got:\n%s", out)
	}
}
