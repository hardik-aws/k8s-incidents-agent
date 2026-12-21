package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// GetPodStatusInput defines parameters accepted by the get_pod_status tool.
type GetPodStatusInput struct {
	Pod        string `json:"pod"`
	Namespace  string `json:"namespace,omitempty"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
	Context    string `json:"context,omitempty"`
}

// GetPodStatusTool reports pod phase, conditions and per-container state (including init containers,
// restart counts, termination reasons and exit codes) via kubectl get pod -o json.
type GetPodStatusTool struct {
	runner CommandRunner
}

// NewGetPodStatusTool creates a get_pod_status tool using the default OS exec runner.
func NewGetPodStatusTool() *GetPodStatusTool {
	return NewGetPodStatusToolWithRunner(defaultCommandRunner)
}

// NewGetPodStatusToolWithRunner creates a get_pod_status tool with a custom CommandRunner.
func NewGetPodStatusToolWithRunner(runner CommandRunner) *GetPodStatusTool {
	if runner == nil {
		runner = defaultCommandRunner
	}
	return &GetPodStatusTool{runner: runner}
}

func (t *GetPodStatusTool) Name() string { return "get_pod_status" }

func (t *GetPodStatusTool) Description() string {
	return "Fetches pod phase, conditions, and every container's state (init and sidecar included): restarts, waiting/terminated reason, exit code, last termination and memory limit."
}

func (t *GetPodStatusTool) Parameters() ParameterSchema {
	return ParameterSchema{
		Type: "object",
		Properties: map[string]ParameterSchema{
			"pod":       {Type: "string", Description: "Name of the Kubernetes pod."},
			"namespace": {Type: "string", Description: "Kubernetes namespace of the pod."},
		},
		Required: []string{"pod"},
	}
}

// Execute runs get_pod_status using JSON-encoded GetPodStatusInput arguments.
func (t *GetPodStatusTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var input GetPodStatusInput
	if err := json.Unmarshal(rawArgs, &input); err != nil {
		return "", fmt.Errorf("decode get_pod_status args: %w", err)
	}
	return t.Fetch(ctx, input)
}

// Fetch runs kubectl get pod -o json and renders a compact key=value summary.
func (t *GetPodStatusTool) Fetch(ctx context.Context, input GetPodStatusInput) (string, error) {
	pod := strings.TrimSpace(input.Pod)
	if pod == "" {
		return "", fmt.Errorf("get_pod_status: pod name is required")
	}
	args := []string{"get", "pod", pod}
	args = appendFlags(args, input.Namespace, input.Kubeconfig, input.Context)
	args = append(args, "-o", "json")

	stdout, stderr, err := t.runner(ctx, "kubectl", args...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("kubectl get pod failed: %s", msg)
	}
	return renderPodStatus(stdout)
}

type podJSON struct {
	Metadata struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	Spec struct {
		NodeName       string          `json:"nodeName"`
		Containers     []specContainer `json:"containers"`
		InitContainers []specContainer `json:"initContainers"`
	} `json:"spec"`
	Status struct {
		Phase      string `json:"phase"`
		Reason     string `json:"reason"`
		Message    string `json:"message"`
		Conditions []struct {
			Type    string `json:"type"`
			Status  string `json:"status"`
			Reason  string `json:"reason"`
			Message string `json:"message"`
		} `json:"conditions"`
		ContainerStatuses     []statusJSON `json:"containerStatuses"`
		InitContainerStatuses []statusJSON `json:"initContainerStatuses"`
	} `json:"status"`
}

type specContainer struct {
	Name      string `json:"name"`
	Resources struct {
		Limits map[string]string `json:"limits"`
	} `json:"resources"`
}

type stateJSON struct {
	Waiting *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"waiting"`
	Running *struct {
		StartedAt string `json:"startedAt"`
	} `json:"running"`
	Terminated *struct {
		Reason     string `json:"reason"`
		Message    string `json:"message"`
		ExitCode   int    `json:"exitCode"`
		FinishedAt string `json:"finishedAt"`
	} `json:"terminated"`
}

type statusJSON struct {
	Name         string    `json:"name"`
	Ready        bool      `json:"ready"`
	RestartCount int       `json:"restartCount"`
	State        stateJSON `json:"state"`
	LastState    stateJSON `json:"lastState"`
}

func renderPodStatus(raw string) (string, error) {
	var p podJSON
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return "", fmt.Errorf("decode pod json: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Pod: %s/%s\n", p.Metadata.Namespace, p.Metadata.Name)
	fmt.Fprintf(&b, "phase=%s node=%s reason=%s message=%s\n", p.Status.Phase, kvVal(p.Spec.NodeName), kvVal(p.Status.Reason), strconv.Quote(oneLine(p.Status.Message)))

	b.WriteString("=== Pod Conditions ===\n")
	for _, c := range p.Status.Conditions {
		fmt.Fprintf(&b, "condition=%s status=%s reason=%s message=%s\n", c.Type, c.Status, kvVal(c.Reason), strconv.Quote(oneLine(c.Message)))
	}

	limits := map[string]string{}
	for _, c := range append(append([]specContainer{}, p.Spec.InitContainers...), p.Spec.Containers...) {
		limits[c.Name] = c.Resources.Limits["memory"]
	}

	b.WriteString("=== Container Statuses ===\n")
	write := func(kind string, list []statusJSON) {
		for _, s := range list {
			state, reason, msg, exit := describeState(s.State)
			fmt.Fprintf(&b, "container=%s kind=%s ready=%t restarts=%d state=%s reason=%s exit_code=%s message=%s",
				s.Name, kind, s.Ready, s.RestartCount, state, kvVal(reason), exit, strconv.Quote(oneLine(msg)))
			if s.LastState.Terminated != nil {
				lt := s.LastState.Terminated
				fmt.Fprintf(&b, " last_reason=%s last_exit_code=%d last_finished=%s", kvVal(lt.Reason), lt.ExitCode, kvVal(lt.FinishedAt))
			}
			fmt.Fprintf(&b, " mem_limit=%s\n", kvVal(limits[s.Name]))
		}
	}
	write("init", p.Status.InitContainerStatuses)
	write("main", p.Status.ContainerStatuses)
	return b.String(), nil
}

func describeState(s stateJSON) (state, reason, msg, exit string) {
	exit = "-"
	switch {
	case s.Waiting != nil:
		return "waiting", s.Waiting.Reason, s.Waiting.Message, exit
	case s.Terminated != nil:
		return "terminated", s.Terminated.Reason, s.Terminated.Message, strconv.Itoa(s.Terminated.ExitCode)
	case s.Running != nil:
		return "running", "", "", exit
	}
	return "unknown", "", "", exit
}

func kvVal(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return strings.ReplaceAll(strings.TrimSpace(s), " ", "_")
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// ContainerStatus is one parsed container row from get_pod_status output.
type ContainerStatus struct {
	Name         string
	Init         bool
	Ready        bool
	Restarts     int
	State        string
	Reason       string
	ExitCode     string // "-" when not terminated
	Message      string
	LastReason   string
	LastExitCode string // "" when no previous termination
	LastFinished string
	MemLimit     string
}

// PodCondition is one parsed pod condition row.
type PodCondition struct{ Type, Status, Reason, Message string }

// PodStatus is the parsed form of get_pod_status output.
type PodStatus struct {
	Phase      string
	Conditions []PodCondition
	Containers []ContainerStatus
}

var kvRe = regexp.MustCompile(`(\w+)=("(?:[^"\\]|\\.)*"|\S*)`)

func parseKV(line string) map[string]string {
	out := map[string]string{}
	for _, m := range kvRe.FindAllStringSubmatch(line, -1) {
		v := m[2]
		if strings.HasPrefix(v, `"`) {
			if u, err := strconv.Unquote(v); err == nil {
				v = u
			}
		}
		if v == "-" {
			v = ""
		}
		out[m[1]] = v
	}
	return out
}

// ParsePodStatus parses get_pod_status output back into structured rows.
func ParsePodStatus(text string) PodStatus {
	var ps PodStatus
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "phase="):
			ps.Phase = parseKV(line)["phase"]
		case strings.HasPrefix(line, "condition="):
			kv := parseKV(line)
			ps.Conditions = append(ps.Conditions, PodCondition{kv["condition"], kv["status"], kv["reason"], kv["message"]})
		case strings.HasPrefix(line, "container="):
			kv := parseKV(line)
			restarts, _ := strconv.Atoi(kv["restarts"])
			ps.Containers = append(ps.Containers, ContainerStatus{
				Name: kv["container"], Init: kv["kind"] == "init", Ready: kv["ready"] == "true", Restarts: restarts,
				State: kv["state"], Reason: kv["reason"], ExitCode: kv["exit_code"], Message: kv["message"],
				LastReason: kv["last_reason"], LastExitCode: kv["last_exit_code"], LastFinished: kv["last_finished"],
				MemLimit: kv["mem_limit"],
			})
		}
	}
	return ps
}
