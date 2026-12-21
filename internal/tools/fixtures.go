package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// NewFixtureRegistry returns a Registry backed by synthetic kubectl fixture files under baseDir.
// Expected layout per pod: <baseDir>/<namespace>/<pod>/{logs.txt,previous_logs.txt,events.txt,deployment_history.txt}
// (or <baseDir>/<pod>/... when namespace is omitted).
func NewFixtureRegistry(baseDir string) *Registry {
	runner := newFixtureCommandRunner(baseDir)
	return NewRegistry(
		NewGetPodLogsToolWithRunner(runner),
		NewGetPodEventsToolWithRunner(runner),
		NewGetPodStatusToolWithRunner(runner),
		NewGetDeploymentHistoryToolWithRunner(runner),
		NewGetNodeInfoToolWithRunner(runner),
	)
}

func newFixtureCommandRunner(baseDir string) CommandRunner {
	return func(_ context.Context, _ string, args ...string) (string, string, error) {
		if len(args) == 0 {
			return "", "no kubectl arguments", fmt.Errorf("exit status 1")
		}
		ns := extractFlagValue(args, "-n")

		switch args[0] {
		case "logs":
			pod := args[1]
			isPrev := hasFlag(args, "--previous")
			fileName := "logs.txt"
			if isPrev {
				fileName = "previous_logs.txt"
			}
			return readFixture(baseDir, ns, pod, fileName)

		case "get":
			if len(args) >= 2 && args[1] == "events" {
				selector := extractFlagValue(args, "--field-selector")
				pod := strings.TrimPrefix(selector, "involvedObject.name=")
				return readFixture(baseDir, ns, pod, "events.txt")
			}
			if len(args) >= 3 && args[1] == "pod" {
				pod := args[2]
				joined := strings.Join(args, " ")
				if hasFlag(args, "json") {
					return readFixture(baseDir, ns, pod, "pod_status.json")
				}
				if strings.Contains(joined, ".spec.nodeName") {
					if out, _, err := readFixture(baseDir, ns, pod, "node_name.txt"); err == nil {
						return strings.TrimSpace(out), "", nil
					}
					return "fixture-node-01", "", nil
				}
				if out, _, err := readFixture(baseDir, ns, pod, "owner_pod.txt"); err == nil {
					return out, "", nil
				}
				return "Deployment/" + inferDeploymentFromPod(pod), "", nil
			}
			if len(args) >= 2 && (args[1] == "node" || args[1] == "nodes") {
				nodeName := ""
				if args[1] == "node" && len(args) >= 3 && !strings.HasPrefix(args[2], "-") {
					nodeName = args[2]
				}
				if out, _, err := readFixture(baseDir, "_nodes", nodeName, "status.txt"); err == nil {
					return out, "", nil
				}
				if nodeName != "" {
					return fmt.Sprintf("NAME     STATUS   ROLES    AGE   VERSION\n%s   Ready    <none>   10d   v1.30.3\n", nodeName), "", nil
				}
				return "NAME              STATUS   ROLES    AGE   VERSION\nfixture-node-01   Ready    <none>   10d   v1.30.3\n", "", nil
			}
			if len(args) >= 2 && args[1] == "rs" {
				if len(args) >= 3 && !strings.HasPrefix(args[2], "-") {
					rs := args[2]
					if idx := strings.LastIndex(rs, "-"); idx > 0 {
						return "Deployment/" + rs[:idx], "", nil
					}
					return "Deployment/" + rs, "", nil
				}
				return readFirstFixtureInNamespace(baseDir, ns, "replicasets.txt")
			}

		case "describe":
			if len(args) >= 3 && args[1] == "node" {
				if out, _, err := readFixture(baseDir, "_nodes", args[2], "describe.txt"); err == nil {
					return out, "", nil
				}
				return fmt.Sprintf("Name: %s\nConditions:\n  MemoryPressure   False\n  DiskPressure     False\n  PIDPressure      False\n  Ready            True\n", args[2]), "", nil
			}

		case "top":
			if len(args) >= 2 && (args[1] == "node" || args[1] == "nodes") {
				nodeName := ""
				if args[1] == "node" && len(args) >= 3 && !strings.HasPrefix(args[2], "-") {
					nodeName = args[2]
				}
				if out, _, err := readFixture(baseDir, "_nodes", nodeName, "top.txt"); err == nil {
					return out, "", nil
				}
				return "", "metrics not available in fixture", fmt.Errorf("exit status 1")
			}

		case "rollout":
			if len(args) >= 3 && args[1] == "history" {
				target := args[2] // e.g. deployment/orders-api
				parts := strings.SplitN(target, "/", 2)
				depName := target
				if len(parts) == 2 {
					depName = parts[1]
				}
				return readFixtureByDeployment(baseDir, ns, depName, "deployment_history.txt")
			}
		}

		return "", fmt.Sprintf("unsupported fixture kubectl command: %v", args), fmt.Errorf("exit status 1")
	}
}

func readFixture(baseDir, ns, pod, fileName string) (string, string, error) {
	candidates := []string{}
	if ns != "" && pod != "" {
		candidates = append(candidates, filepath.Join(baseDir, ns, pod, fileName))
	}
	if pod != "" {
		candidates = append(candidates, filepath.Join(baseDir, pod, fileName))
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err == nil {
			text := string(data)
			if strings.HasPrefix(strings.TrimSpace(text), "ERROR_STDERR:") {
				errMsg := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "ERROR_STDERR:"))
				return "", errMsg, fmt.Errorf("exit status 1")
			}
			return text, "", nil
		}
	}
	return "", fmt.Sprintf("fixture %s not found for ns=%q pod=%q", fileName, ns, pod), fmt.Errorf("exit status 1")
}

func readFixtureByDeployment(baseDir, ns, depName, fileName string) (string, string, error) {
	// Search matching pod directory under <baseDir>/<ns>/* or <baseDir>/*
	searchDirs := []string{}
	if ns != "" {
		searchDirs = append(searchDirs, filepath.Join(baseDir, ns))
	}
	searchDirs = append(searchDirs, baseDir)

	for _, dir := range searchDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if entry.Name() == depName || strings.HasPrefix(entry.Name(), depName+"-") {
				p := filepath.Join(dir, entry.Name(), fileName)
				if data, err := os.ReadFile(p); err == nil {
					return string(data), "", nil
				}
			}
		}
	}
	return "", fmt.Sprintf("fixture %s not found for deployment=%q", fileName, depName), fmt.Errorf("exit status 1")
}

func readFirstFixtureInNamespace(baseDir, ns, fileName string) (string, string, error) {
	if ns != "" {
		nsDir := filepath.Join(baseDir, ns)
		if entries, err := os.ReadDir(nsDir); err == nil {
			var combined strings.Builder
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				if data, err := os.ReadFile(filepath.Join(nsDir, entry.Name(), fileName)); err == nil {
					combined.WriteString(strings.TrimSpace(string(data)))
					combined.WriteString("\n")
				}
			}
			if combined.Len() > 0 {
				return combined.String(), "", nil
			}
		}
	}
	return "", fmt.Sprintf("fixture %s not found", fileName), fmt.Errorf("exit status 1")
}

func extractFlagValue(args []string, flagName string) string {
	prefix := flagName + "="
	for i, arg := range args {
		if arg == flagName && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(arg, prefix) {
			return strings.TrimPrefix(arg, prefix)
		}
	}
	return ""
}

func hasFlag(args []string, flagName string) bool {
	for _, arg := range args {
		if arg == flagName {
			return true
		}
	}
	return false
}

func inferDeploymentFromPod(pod string) string {
	// Typical pod name: <deploy>-<rs-hash>-<pod-hash>
	parts := strings.Split(pod, "-")
	if len(parts) >= 3 {
		return strings.Join(parts[:len(parts)-2], "-")
	}
	return pod
}
