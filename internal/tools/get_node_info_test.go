package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestGetNodeInfoResolvesFromPodAndCollectsDetails(t *testing.T) {
	var seenCmds []string

	tool := NewGetNodeInfoToolWithRunner(func(_ context.Context, name string, args ...string) (string, string, error) {
		cmd := name + " " + strings.Join(args, " ")
		seenCmds = append(seenCmds, cmd)

		switch {
		case strings.Contains(cmd, "get pod cart-service-1 -n checkout -o jsonpath={.spec.nodeName}"):
			return "gke-prod-pool-1-node-04", "", nil
		case strings.Contains(cmd, "get node gke-prod-pool-1-node-04 -o wide"):
			return "NAME                      STATUS   ROLES    AGE   VERSION\ngke-prod-pool-1-node-04   Ready    <none>   12d   v1.30.4\n", "", nil
		case strings.Contains(cmd, "describe node gke-prod-pool-1-node-04"):
			return "Conditions:\n  MemoryPressure   True   KubeletHasMemoryPressure\n  Ready            True   KubeletReady\n", "", nil
		case strings.Contains(cmd, "top node gke-prod-pool-1-node-04"):
			return "NAME                      CPU(cores)   CPU%   MEMORY(bytes)   MEMORY%\ngke-prod-pool-1-node-04   1800m        45%    14600Mi         98%\n", "", nil
		case strings.Contains(cmd, "get events -A --field-selector=involvedObject.name=gke-prod-pool-1-node-04"):
			return "2m  Warning  EvictionThresholdMet  node/gke-prod-pool-1-node-04  Attempting to reclaim memory\n", "", nil
		default:
			return "", "unexpected cmd", errors.New("unexpected")
		}
	})

	reg := NewRegistry(tool)
	rawArgs, _ := json.Marshal(GetNodeInfoInput{
		Pod:       "cart-service-1",
		Namespace: "checkout",
	})

	out, err := reg.Execute(context.Background(), "get_node_info", rawArgs)
	if err != nil {
		t.Fatalf("Execute() failed: %v", err)
	}

	for _, want := range []string{
		"Node: gke-prod-pool-1-node-04",
		"MemoryPressure   True",
		"14600Mi         98%",
		"EvictionThresholdMet",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\nOutput:\n%s", want, out)
		}
	}
	if len(seenCmds) != 5 {
		t.Errorf("expected 5 kubectl calls, got %d: %v", len(seenCmds), seenCmds)
	}
}

func TestGetNodeInfoClusterOverviewAndUnscheduledPod(t *testing.T) {
	overviewTool := NewGetNodeInfoToolWithRunner(func(_ context.Context, _ string, args ...string) (string, string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "get nodes -o wide") {
			return "NAME     STATUS     ROLES    AGE   VERSION\nnode-1   Ready      <none>   5d    v1.30.3\nnode-2   NotReady   <none>   5d    v1.30.3\n", "", nil
		}
		if strings.Contains(joined, "top nodes") {
			return "", "metrics API not available", errors.New("exit status 1")
		}
		return "", "unscheduled", nil
	})

	out, err := overviewTool.Fetch(context.Background(), GetNodeInfoInput{})
	if err != nil {
		t.Fatalf("Fetch() cluster overview failed: %v", err)
	}
	if !strings.Contains(out, "node-2   NotReady") {
		t.Errorf("expected NotReady node in cluster overview, got:\n%s", out)
	}

	unscheduledTool := NewGetNodeInfoToolWithRunner(func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "", "", nil
	})
	if _, err := unscheduledTool.Fetch(context.Background(), GetNodeInfoInput{Pod: "pending-pod", Namespace: "ml"}); err == nil {
		t.Fatal("expected error when pod has empty spec.nodeName")
	}
}
