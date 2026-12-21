package investigator

import (
	"fmt"
	"strings"

	"github.com/hardikshah/k8s-incidents-agent/internal/tools"
)

// exitCodeHint explains common container exit codes.
func exitCodeHint(code string) string {
	switch code {
	case "137":
		return "SIGKILL (OOM kill or forced termination)"
	case "139":
		return "SIGSEGV (segmentation fault)"
	case "143":
		return "SIGTERM (graceful shutdown requested)"
	case "126":
		return "command found but not executable"
	case "127":
		return "command not found"
	case "1":
		return "application error"
	}
	return ""
}

// podStatusSignals converts pod/container status into log-like lines so the rule engine can match
// authoritative kubelet state (OOMKilled, CrashLoopBackOff, ImagePullBackOff, Unschedulable, ...).
func podStatusSignals(ps tools.PodStatus) string {
	var out []string
	for _, c := range ps.Conditions {
		if c.Status == "False" && c.Reason != "" {
			out = append(out, fmt.Sprintf("WARN pod condition %s=False reason=%s message=%s", c.Type, c.Reason, c.Message))
		}
	}
	for _, c := range ps.Containers {
		kind := "container"
		if c.Init {
			kind = "init container"
		}
		if c.State == "waiting" && c.Reason != "" && c.Reason != "ContainerCreating" && c.Reason != "PodInitializing" {
			out = append(out, fmt.Sprintf("ERROR %s %q waiting: reason=%s %s", kind, c.Name, c.Reason, c.Message))
		}
		if c.State == "terminated" && (c.Reason != "Completed" || c.ExitCode != "0") {
			out = append(out, terminationLine(kind, c.Name, "terminated", c.Reason, c.ExitCode, "", c.MemLimit))
		}
		if c.LastExitCode != "" && c.LastReason != "Completed" {
			out = append(out, terminationLine(kind, c.Name, "last terminated", c.LastReason, c.LastExitCode, c.LastFinished, c.MemLimit))
		}
	}
	return strings.Join(out, "\n")
}

func terminationLine(kind, name, verb, reason, exit, finished, memLimit string) string {
	line := fmt.Sprintf("ERROR %s %q %s: reason=%s exitCode=%s", kind, name, verb, reason, exit)
	if hint := exitCodeHint(exit); hint != "" {
		line += " (" + hint + ")"
	}
	if memLimit != "" && (reason == "OOMKilled" || exit == "137") {
		line += " memoryLimit=" + memLimit
	}
	if finished != "" {
		line = finished + " " + line
	}
	return line
}

// unhealthyContainers returns containers (init included) that restarted, are not ready, or terminated abnormally.
func unhealthyContainers(ps tools.PodStatus) []tools.ContainerStatus {
	var out []tools.ContainerStatus
	for _, c := range ps.Containers {
		abnormal := c.State == "terminated" && (c.Reason != "Completed" || c.ExitCode != "0")
		if c.Restarts > 0 || abnormal || (!c.Init && !c.Ready && c.State != "terminated") {
			out = append(out, c)
		}
	}
	return out
}
