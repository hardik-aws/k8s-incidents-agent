package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// GetNodeInfoInput defines parameters accepted by the get_node_info tool.
type GetNodeInfoInput struct {
	Node       string `json:"node,omitempty"`
	Pod        string `json:"pod,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
	Context    string `json:"context,omitempty"`
}

// GetNodeInfoTool inspects Kubernetes node health, conditions, capacity, resource usage, and node events via kubectl.
type GetNodeInfoTool struct {
	runner CommandRunner
}

// NewGetNodeInfoTool creates a get_node_info tool using the default OS exec runner.
func NewGetNodeInfoTool() *GetNodeInfoTool {
	return NewGetNodeInfoToolWithRunner(defaultCommandRunner)
}

// NewGetNodeInfoToolWithRunner creates a get_node_info tool with a custom CommandRunner.
func NewGetNodeInfoToolWithRunner(runner CommandRunner) *GetNodeInfoTool {
	if runner == nil {
		runner = defaultCommandRunner
	}
	return &GetNodeInfoTool{runner: runner}
}

func (t *GetNodeInfoTool) Name() string {
	return "get_node_info"
}

func (t *GetNodeInfoTool) Description() string {
	return "Fetches Kubernetes node status, conditions (Ready, MemoryPressure, DiskPressure, PIDPressure), allocatable capacity, taints, resource usage, and node events (resolving the node from a pod if node is omitted)."
}

func (t *GetNodeInfoTool) Parameters() ParameterSchema {
	return ParameterSchema{
		Type: "object",
		Properties: map[string]ParameterSchema{
			"node": {
				Type:        "string",
				Description: "Kubernetes node name to inspect. If omitted and pod is provided, resolves the node hosting the pod. If both are omitted, lists all nodes.",
			},
			"pod": {
				Type:        "string",
				Description: "Optional pod name used to resolve spec.nodeName when node is omitted.",
			},
			"namespace": {
				Type:        "string",
				Description: "Kubernetes namespace of the pod when resolving node from pod.",
			},
		},
	}
}

// Execute runs get_node_info using JSON-encoded GetNodeInfoInput arguments.
func (t *GetNodeInfoTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var input GetNodeInfoInput
	if err := json.Unmarshal(rawArgs, &input); err != nil {
		return "", fmt.Errorf("decode get_node_info args: %w", err)
	}
	return t.Fetch(ctx, input)
}

// Fetch retrieves node status/details for a named node, a pod's scheduled node, or all cluster nodes.
func (t *GetNodeInfoTool) Fetch(ctx context.Context, input GetNodeInfoInput) (string, error) {
	nodeName := strings.TrimSpace(input.Node)
	if nodeName == "" && strings.TrimSpace(input.Pod) != "" {
		resolved, err := t.resolveNodeFromPod(ctx, input)
		if err != nil {
			return "", err
		}
		nodeName = resolved
	}

	if nodeName == "" {
		return t.fetchClusterNodesOverview(ctx, input)
	}

	return t.fetchSingleNode(ctx, nodeName, input)
}

func (t *GetNodeInfoTool) resolveNodeFromPod(ctx context.Context, input GetNodeInfoInput) (string, error) {
	args := []string{"get", "pod", strings.TrimSpace(input.Pod)}
	if ns := strings.TrimSpace(input.Namespace); ns != "" {
		args = append(args, "-n", ns)
	}
	args = append(args, "-o", "jsonpath={.spec.nodeName}")
	args = appendNodeClusterFlags(args, input)

	stdout, stderr, err := t.runner(ctx, "kubectl", args...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("resolve node from pod %q failed: %s", input.Pod, msg)
	}
	nodeName := strings.TrimSpace(stdout)
	if nodeName == "" {
		return "", fmt.Errorf("pod %q is not scheduled to a node yet (spec.nodeName is empty)", input.Pod)
	}
	return nodeName, nil
}

func (t *GetNodeInfoTool) fetchSingleNode(ctx context.Context, nodeName string, input GetNodeInfoInput) (string, error) {
	getArgs := appendNodeClusterFlags([]string{"get", "node", nodeName, "-o", "wide"}, input)
	getOut, getErrOut, err := t.runner(ctx, "kubectl", getArgs...)
	if err != nil {
		msg := strings.TrimSpace(getErrOut)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("kubectl get node %s failed: %s", nodeName, msg)
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Node: %s\n", nodeName))
	b.WriteString("=== Node Status ===\n")
	b.WriteString(strings.TrimSpace(getOut))
	b.WriteString("\n")

	descArgs := appendNodeClusterFlags([]string{"describe", "node", nodeName}, input)
	if descOut, _, descErr := t.runner(ctx, "kubectl", descArgs...); descErr == nil && strings.TrimSpace(descOut) != "" {
		b.WriteString("\n=== Node Conditions, Capacity & Pods ===\n")
		b.WriteString(strings.TrimSpace(descOut))
		b.WriteString("\n")
	}

	topArgs := appendNodeClusterFlags([]string{"top", "node", nodeName}, input)
	if topOut, _, topErr := t.runner(ctx, "kubectl", topArgs...); topErr == nil && strings.TrimSpace(topOut) != "" {
		b.WriteString("\n=== Node Resource Usage ===\n")
		b.WriteString(strings.TrimSpace(topOut))
		b.WriteString("\n")
	}

	evArgs := appendNodeClusterFlags([]string{
		"get", "events", "-A",
		"--field-selector=involvedObject.name=" + nodeName,
		"--sort-by=.lastTimestamp",
	}, input)
	if evOut, _, evErr := t.runner(ctx, "kubectl", evArgs...); evErr == nil && strings.TrimSpace(evOut) != "" {
		b.WriteString("\n=== Node Events ===\n")
		b.WriteString(strings.TrimSpace(evOut))
		b.WriteString("\n")
	}

	return b.String(), nil
}

func (t *GetNodeInfoTool) fetchClusterNodesOverview(ctx context.Context, input GetNodeInfoInput) (string, error) {
	getArgs := appendNodeClusterFlags([]string{"get", "nodes", "-o", "wide"}, input)
	getOut, getErrOut, err := t.runner(ctx, "kubectl", getArgs...)
	if err != nil {
		msg := strings.TrimSpace(getErrOut)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("kubectl get nodes failed: %s", msg)
	}

	var b strings.Builder
	b.WriteString("=== Cluster Nodes ===\n")
	b.WriteString(strings.TrimSpace(getOut))
	b.WriteString("\n")

	topArgs := appendNodeClusterFlags([]string{"top", "nodes"}, input)
	if topOut, _, topErr := t.runner(ctx, "kubectl", topArgs...); topErr == nil && strings.TrimSpace(topOut) != "" {
		b.WriteString("\n=== Cluster Node Resource Usage ===\n")
		b.WriteString(strings.TrimSpace(topOut))
		b.WriteString("\n")
	}

	return b.String(), nil
}

func appendNodeClusterFlags(args []string, input GetNodeInfoInput) []string {
	if kc := strings.TrimSpace(input.Kubeconfig); kc != "" {
		args = append(args, "--kubeconfig="+kc)
	}
	if kcCtx := strings.TrimSpace(input.Context); kcCtx != "" {
		args = append(args, "--context="+kcCtx)
	}
	return args
}
