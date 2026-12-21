package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// GetPodEventsInput defines parameters accepted by the get_pod_events tool.
type GetPodEventsInput struct {
	Pod           string `json:"pod"`
	Namespace     string `json:"namespace,omitempty"`
	FieldSelector string `json:"field_selector,omitempty"`
	Kubeconfig    string `json:"kubeconfig,omitempty"`
	Context       string `json:"context,omitempty"`
}

// GetPodEventsTool fetches Kubernetes events for a pod using kubectl.
type GetPodEventsTool struct {
	runner CommandRunner
}

// NewGetPodEventsTool creates a get_pod_events tool using the default OS exec runner.
func NewGetPodEventsTool() *GetPodEventsTool {
	return NewGetPodEventsToolWithRunner(defaultCommandRunner)
}

// NewGetPodEventsToolWithRunner creates a get_pod_events tool with a custom CommandRunner.
func NewGetPodEventsToolWithRunner(runner CommandRunner) *GetPodEventsTool {
	if runner == nil {
		runner = defaultCommandRunner
	}
	return &GetPodEventsTool{runner: runner}
}

func (t *GetPodEventsTool) Name() string {
	return "get_pod_events"
}

func (t *GetPodEventsTool) Description() string {
	return "Fetches Kubernetes events related to a specific pod (scheduling, image pull, probe, OOM, mount, and backoff events) via kubectl get events."
}

func (t *GetPodEventsTool) Parameters() ParameterSchema {
	return ParameterSchema{
		Type: "object",
		Properties: map[string]ParameterSchema{
			"pod": {
				Type:        "string",
				Description: "Name of the Kubernetes pod to fetch events for.",
			},
			"namespace": {
				Type:        "string",
				Description: "Kubernetes namespace of the pod (defaults to current kubeconfig namespace).",
			},
			"field_selector": {
				Type:        "string",
				Description: "Optional custom kubectl --field-selector (defaults to involvedObject.name=<pod>).",
			},
		},
		Required: []string{"pod"},
	}
}

// Execute runs get_pod_events using JSON-encoded GetPodEventsInput arguments.
func (t *GetPodEventsTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var input GetPodEventsInput
	if err := json.Unmarshal(rawArgs, &input); err != nil {
		return "", fmt.Errorf("decode get_pod_events args: %w", err)
	}
	return t.Fetch(ctx, input)
}

// Fetch executes kubectl get events for the specified pod and returns raw event text.
func (t *GetPodEventsTool) Fetch(ctx context.Context, input GetPodEventsInput) (string, error) {
	pod := strings.TrimSpace(input.Pod)
	if pod == "" && strings.TrimSpace(input.FieldSelector) == "" {
		return "", fmt.Errorf("get_pod_events: pod name or field_selector is required")
	}

	args := buildKubectlEventsArgs(input)
	stdout, stderr, err := t.runner(ctx, "kubectl", args...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("kubectl get events failed: %s", msg)
	}
	return stdout, nil
}

func buildKubectlEventsArgs(input GetPodEventsInput) []string {
	args := []string{"get", "events"}
	if ns := strings.TrimSpace(input.Namespace); ns != "" {
		args = append(args, "-n", ns)
	}

	selector := strings.TrimSpace(input.FieldSelector)
	if selector == "" {
		selector = "involvedObject.name=" + strings.TrimSpace(input.Pod)
	}
	args = append(args, "--field-selector="+selector, "--sort-by=.lastTimestamp")

	if kc := strings.TrimSpace(input.Kubeconfig); kc != "" {
		args = append(args, "--kubeconfig="+kc)
	}
	if kcCtx := strings.TrimSpace(input.Context); kcCtx != "" {
		args = append(args, "--context="+kcCtx)
	}
	return args
}
