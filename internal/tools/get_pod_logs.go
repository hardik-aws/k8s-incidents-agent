package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// GetPodLogsInput defines parameters accepted by the get_pod_logs tool.
type GetPodLogsInput struct {
	Pod        string `json:"pod"`
	Namespace  string `json:"namespace,omitempty"`
	Container  string `json:"container,omitempty"`
	Previous   bool   `json:"previous,omitempty"`
	TailLines  int    `json:"tail_lines,omitempty"`
	Since      string `json:"since,omitempty"`
	Timestamps bool   `json:"timestamps,omitempty"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
	Context    string `json:"context,omitempty"`
}

// CommandRunner executes an external command and returns stdout/stderr.
// Abstracted for deterministic testing without a live Kubernetes cluster.
type CommandRunner func(ctx context.Context, name string, args ...string) (stdout string, stderr string, err error)

// GetPodLogsTool fetches Kubernetes pod logs using kubectl.
type GetPodLogsTool struct {
	runner CommandRunner
}

// NewGetPodLogsTool creates a get_pod_logs tool using the default OS exec runner.
func NewGetPodLogsTool() *GetPodLogsTool {
	return NewGetPodLogsToolWithRunner(defaultCommandRunner)
}

// NewGetPodLogsToolWithRunner creates a get_pod_logs tool with a custom CommandRunner.
func NewGetPodLogsToolWithRunner(runner CommandRunner) *GetPodLogsTool {
	if runner == nil {
		runner = defaultCommandRunner
	}
	return &GetPodLogsTool{runner: runner}
}

func (t *GetPodLogsTool) Name() string {
	return "get_pod_logs"
}

func (t *GetPodLogsTool) Description() string {
	return "Fetches logs from a Kubernetes pod (current or previous terminated container) via kubectl logs."
}

func (t *GetPodLogsTool) Parameters() ParameterSchema {
	return ParameterSchema{
		Type: "object",
		Properties: map[string]ParameterSchema{
			"pod": {
				Type:        "string",
				Description: "Name of the Kubernetes pod to fetch logs from.",
			},
			"namespace": {
				Type:        "string",
				Description: "Kubernetes namespace of the pod (defaults to current kubeconfig namespace).",
			},
			"container": {
				Type:        "string",
				Description: "Optional container name inside the pod.",
			},
			"previous": {
				Type:        "boolean",
				Description: "If true, return logs from the previous terminated instance of the container.",
			},
			"tail_lines": {
				Type:        "integer",
				Description: "Number of recent log lines to return (default 500).",
			},
			"since": {
				Type:        "string",
				Description: "Only return logs newer than a relative duration like 15m or 1h.",
			},
			"timestamps": {
				Type:        "boolean",
				Description: "Include RFC3339 timestamps on each log line.",
			},
		},
		Required: []string{"pod"},
	}
}

// Execute runs get_pod_logs using JSON-encoded GetPodLogsInput arguments.
func (t *GetPodLogsTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var input GetPodLogsInput
	if err := json.Unmarshal(rawArgs, &input); err != nil {
		return "", fmt.Errorf("decode get_pod_logs args: %w", err)
	}
	return t.Fetch(ctx, input)
}

// Fetch executes kubectl logs with typed options and returns raw log text.
func (t *GetPodLogsTool) Fetch(ctx context.Context, input GetPodLogsInput) (string, error) {
	pod := strings.TrimSpace(input.Pod)
	if pod == "" {
		return "", fmt.Errorf("get_pod_logs: pod name is required")
	}

	args := buildKubectlLogsArgs(input)
	stdout, stderr, err := t.runner(ctx, "kubectl", args...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("kubectl logs failed: %s", msg)
	}
	return stdout, nil
}

func buildKubectlLogsArgs(input GetPodLogsInput) []string {
	args := []string{"logs", strings.TrimSpace(input.Pod)}
	if ns := strings.TrimSpace(input.Namespace); ns != "" {
		args = append(args, "-n", ns)
	}
	if c := strings.TrimSpace(input.Container); c != "" {
		args = append(args, "-c", c)
	}
	if input.Previous {
		args = append(args, "--previous")
	}
	tail := input.TailLines
	if tail <= 0 {
		tail = 500
	}
	args = append(args, "--tail="+strconv.Itoa(tail))
	if since := strings.TrimSpace(input.Since); since != "" {
		args = append(args, "--since="+since)
	}
	if input.Timestamps {
		args = append(args, "--timestamps")
	}
	if kc := strings.TrimSpace(input.Kubeconfig); kc != "" {
		args = append(args, "--kubeconfig="+kc)
	}
	if kcCtx := strings.TrimSpace(input.Context); kcCtx != "" {
		args = append(args, "--context="+kcCtx)
	}
	return args
}

const (
	commandTimeout   = 20 * time.Second
	maxCommandOutput = 4 << 20 // 4 MiB per stream
)

// cappedBuffer keeps at most maxCommandOutput bytes and drops the rest, so a huge response cannot exhaust memory.
type cappedBuffer struct {
	bytes.Buffer
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := maxCommandOutput - b.Len(); len(p) > room {
		b.truncated = true
		if room > 0 {
			b.Buffer.Write(p[:room])
		}
		return len(p), nil // report success so the child process is not killed by a short write
	}
	return b.Buffer.Write(p)
}

func defaultCommandRunner(ctx context.Context, name string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var outBuf, errBuf cappedBuffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	out := outBuf.String()
	if outBuf.truncated {
		out += "\n...[output truncated]...\n"
	}
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("%s timed out after %s", name, commandTimeout)
	}
	return out, errBuf.String(), err
}
