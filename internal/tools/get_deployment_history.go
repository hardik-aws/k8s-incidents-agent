package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// GetDeploymentHistoryInput defines parameters accepted by the get_deployment_history tool.
type GetDeploymentHistoryInput struct {
	Deployment string `json:"deployment,omitempty"`
	Pod        string `json:"pod,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	Revision   int    `json:"revision,omitempty"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
	Context    string `json:"context,omitempty"`
}

// GetDeploymentHistoryTool fetches rollout revisions and recent container image/version changes via kubectl.
type GetDeploymentHistoryTool struct {
	runner CommandRunner
}

// NewGetDeploymentHistoryTool creates a get_deployment_history tool using the default OS exec runner.
func NewGetDeploymentHistoryTool() *GetDeploymentHistoryTool {
	return NewGetDeploymentHistoryToolWithRunner(defaultCommandRunner)
}

// NewGetDeploymentHistoryToolWithRunner creates a get_deployment_history tool with a custom CommandRunner.
func NewGetDeploymentHistoryToolWithRunner(runner CommandRunner) *GetDeploymentHistoryTool {
	if runner == nil {
		runner = defaultCommandRunner
	}
	return &GetDeploymentHistoryTool{runner: runner}
}

func (t *GetDeploymentHistoryTool) Name() string {
	return "get_deployment_history"
}

func (t *GetDeploymentHistoryTool) Description() string {
	return "Fetches Kubernetes rollout history and recent ReplicaSet/image version changes for a deployment (or resolves the owning workload from a pod)."
}

func (t *GetDeploymentHistoryTool) Parameters() ParameterSchema {
	return ParameterSchema{
		Type: "object",
		Properties: map[string]ParameterSchema{
			"deployment": {
				Type:        "string",
				Description: "Name of the Kubernetes Deployment (optional if pod is provided).",
			},
			"pod": {
				Type:        "string",
				Description: "Pod name used to resolve the owning Deployment/StatefulSet/DaemonSet when deployment is omitted.",
			},
			"namespace": {
				Type:        "string",
				Description: "Kubernetes namespace of the workload.",
			},
			"revision": {
				Type:        "integer",
				Description: "Optional specific rollout revision number to inspect.",
			},
		},
	}
}

// Execute runs get_deployment_history using JSON-encoded GetDeploymentHistoryInput arguments.
func (t *GetDeploymentHistoryTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var input GetDeploymentHistoryInput
	if err := json.Unmarshal(rawArgs, &input); err != nil {
		return "", fmt.Errorf("decode get_deployment_history args: %w", err)
	}
	return t.Fetch(ctx, input)
}

// Fetch resolves the target workload (if needed) and returns rollout history plus ReplicaSet image revisions.
func (t *GetDeploymentHistoryTool) Fetch(ctx context.Context, input GetDeploymentHistoryInput) (string, error) {
	kind := "deployment"
	name := strings.TrimSpace(input.Deployment)

	if name == "" {
		pod := strings.TrimSpace(input.Pod)
		if pod == "" {
			return "", fmt.Errorf("get_deployment_history: deployment or pod name is required")
		}
		resolvedKind, resolvedName, err := t.resolveOwnerFromPod(ctx, pod, input)
		if err != nil {
			return "", err
		}
		kind = resolvedKind
		name = resolvedName
	}

	rolloutArgs := buildRolloutHistoryArgs(kind, name, input)
	rolloutOut, rolloutErrOut, err := t.runner(ctx, "kubectl", rolloutArgs...)
	if err != nil {
		msg := strings.TrimSpace(rolloutErrOut)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("kubectl rollout history failed: %s", msg)
	}

	var out strings.Builder
	out.WriteString(fmt.Sprintf("Workload: %s/%s\n", kind, name))
	out.WriteString("=== Rollout History ===\n")
	out.WriteString(strings.TrimSpace(rolloutOut))
	out.WriteString("\n")

	if kind == "deployment" {
		rsArgs := buildReplicaSetVersionsArgs(input)
		rsOut, _, rsErr := t.runner(ctx, "kubectl", rsArgs...)
		if rsErr == nil {
			if filtered := filterReplicaSetRows(rsOut, name); filtered != "" {
				out.WriteString("\n=== Recent ReplicaSet & Image Versions ===\n")
				out.WriteString(filtered)
				out.WriteString("\n")
			}
		}
	}

	return out.String(), nil
}

func (t *GetDeploymentHistoryTool) resolveOwnerFromPod(ctx context.Context, pod string, input GetDeploymentHistoryInput) (string, string, error) {
	podArgs := appendClusterFlags([]string{"get", "pod", pod}, input)
	podArgs = append(podArgs, "-o", "jsonpath={.metadata.ownerReferences[?(@.controller==true)].kind}/{.metadata.ownerReferences[?(@.controller==true)].name}")

	ownerOut, errOut, err := t.runner(ctx, "kubectl", podArgs...)
	if err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = err.Error()
		}
		return "", "", fmt.Errorf("resolve pod owner failed: %s", msg)
	}

	ownerKind, ownerName, ok := splitKindName(ownerOut)
	if !ok {
		return "", "", fmt.Errorf("pod %q has no controller ownerReference", pod)
	}

	if strings.EqualFold(ownerKind, "ReplicaSet") {
		rsArgs := appendClusterFlags([]string{"get", "rs", ownerName}, input)
		rsArgs = append(rsArgs, "-o", "jsonpath={.metadata.ownerReferences[?(@.controller==true)].kind}/{.metadata.ownerReferences[?(@.controller==true)].name}")
		rsOwnerOut, _, rsErr := t.runner(ctx, "kubectl", rsArgs...)
		if rsErr == nil {
			if deployKind, deployName, ok := splitKindName(rsOwnerOut); ok {
				return strings.ToLower(deployKind), deployName, nil
			}
		}
		// Fall back to inferring Deployment name by stripping the pod-template-hash suffix from ReplicaSet.
		if idx := strings.LastIndex(ownerName, "-"); idx > 0 {
			return "deployment", ownerName[:idx], nil
		}
	}

	return strings.ToLower(ownerKind), ownerName, nil
}

func buildRolloutHistoryArgs(kind, name string, input GetDeploymentHistoryInput) []string {
	args := []string{"rollout", "history", kind + "/" + name}
	if input.Revision > 0 {
		args = append(args, fmt.Sprintf("--revision=%d", input.Revision))
	}
	return appendClusterFlags(args, input)
}

func buildReplicaSetVersionsArgs(input GetDeploymentHistoryInput) []string {
	args := []string{
		"get", "rs",
		"--sort-by=.metadata.creationTimestamp",
		"-o", `custom-columns=NAME:.metadata.name,REVISION:.metadata.annotations.deployment\.kubernetes\.io/revision,OWNER:.metadata.ownerReferences[0].name,IMAGES:.spec.template.spec.containers[*].image,CREATED:.metadata.creationTimestamp`,
	}
	return appendClusterFlags(args, input)
}

func appendClusterFlags(args []string, input GetDeploymentHistoryInput) []string {
	return appendFlags(args, input.Namespace, input.Kubeconfig, input.Context)
}

func appendFlags(args []string, namespace, kubeconfig, kubeContext string) []string {
	if ns := strings.TrimSpace(namespace); ns != "" {
		args = append(args, "-n", ns)
	}
	if kc := strings.TrimSpace(kubeconfig); kc != "" {
		args = append(args, "--kubeconfig="+kc)
	}
	if c := strings.TrimSpace(kubeContext); c != "" {
		args = append(args, "--context="+c)
	}
	return args
}

func splitKindName(raw string) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", false
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
}

func filterReplicaSetRows(raw, deployment string) string {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) == 0 {
		return ""
	}
	var kept []string
	prefix := deployment + "-"
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if i == 0 && strings.HasPrefix(trimmed, "NAME") {
			kept = append(kept, trimmed)
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) >= 3 && (fields[2] == deployment || strings.HasPrefix(fields[0], prefix)) {
			kept = append(kept, trimmed)
		}
	}
	// If only the header matched, omit the empty table.
	if len(kept) <= 1 {
		return ""
	}
	return strings.Join(kept, "\n")
}
