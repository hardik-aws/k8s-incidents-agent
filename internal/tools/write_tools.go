package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// WriteGuard controls which mutating tools may run and where.
//
//   - Dry run (apply=false, the default) needs only an allowlisted namespace: kubectl --dry-run=server.
//   - Apply (apply=true) additionally needs Enabled (K8S_AGENT_ALLOW_WRITES=true).
//   - kube-system, kube-public and kube-node-lease are always refused.
type WriteGuard struct {
	Enabled    bool
	Namespaces []string // explicit allowlist; "*" is not accepted
	Nodes      bool     // K8S_AGENT_WRITE_NODES=true: node tools are cluster-wide, so they need their own opt-in
	AuditLog   string   // optional file; every applied action is appended as a JSON line
}

// WriteGuardFromEnv reads K8S_AGENT_ALLOW_WRITES, K8S_AGENT_WRITE_NAMESPACES (comma list) and K8S_AGENT_AUDIT_LOG.
func WriteGuardFromEnv() WriteGuard {
	g := WriteGuard{
		Enabled:  strings.EqualFold(strings.TrimSpace(os.Getenv("K8S_AGENT_ALLOW_WRITES")), "true"),
		AuditLog: strings.TrimSpace(os.Getenv("K8S_AGENT_AUDIT_LOG")),
	}
	g.Nodes = strings.EqualFold(strings.TrimSpace(os.Getenv("K8S_AGENT_WRITE_NODES")), "true")
	for _, ns := range strings.Split(os.Getenv("K8S_AGENT_WRITE_NAMESPACES"), ",") {
		if ns = strings.TrimSpace(ns); ns != "" && ns != "*" {
			g.Namespaces = append(g.Namespaces, ns)
		}
	}
	return g
}

// Available reports whether write tools should be offered at all (at least dry-run).
func (g WriteGuard) Available() bool { return len(g.Namespaces) > 0 }

var protectedNamespaces = map[string]bool{"kube-system": true, "kube-public": true, "kube-node-lease": true}

func (g WriteGuard) checkNamespace(ns string, apply bool) (string, error) {
	ns, err := requireName("namespace", ns)
	if err != nil {
		return "", err
	}
	if protectedNamespaces[ns] {
		return "", fmt.Errorf("namespace %q is protected: write tools never act there", ns)
	}
	allowed := false
	for _, a := range g.Namespaces {
		if a == ns {
			allowed = true
		}
	}
	if !allowed {
		return "", fmt.Errorf("namespace %q is not in K8S_AGENT_WRITE_NAMESPACES", ns)
	}
	return ns, g.checkApply(apply)
}

func (g WriteGuard) checkApply(apply bool) error {
	if apply && !g.Enabled {
		return fmt.Errorf("writes are disabled: set K8S_AGENT_ALLOW_WRITES=true to apply (omit apply for a dry run)")
	}
	return nil
}

// runWrite executes a kubectl mutation as a dry run unless apply is true. Applied actions are audited, and when an
// audit log is configured but cannot be opened the action is refused (fail closed).
func (g WriteGuard) runWrite(ctx context.Context, run CommandRunner, tool string, apply bool, args ...string) (string, error) {
	if !apply {
		args = append(args, "--dry-run=server")
	}
	var audit *os.File
	if apply {
		var err error
		if audit, err = g.openAudit(); err != nil {
			return "", err
		}
		if audit != nil {
			defer audit.Close()
		}
	}
	out, err := kube(ctx, run, args...)
	if err != nil {
		return "", err
	}
	cmd := "kubectl " + strings.Join(args, " ")
	if !apply {
		return fmt.Sprintf("DRY RUN (nothing changed): %s\n%s\nRe-run with apply=true to execute.\n", cmd, strings.TrimSpace(out)), nil
	}
	writeAudit(audit, tool, cmd)
	return fmt.Sprintf("APPLIED: %s\n%s\n", cmd, strings.TrimSpace(out)), nil
}

// openAudit opens the audit log before an action runs. It returns (nil, nil) when no log is configured.
func (g WriteGuard) openAudit() (*os.File, error) {
	if g.AuditLog == "" {
		return nil, nil
	}
	f, err := os.OpenFile(g.AuditLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("refusing to act: audit log %q is not writable: %w", g.AuditLog, err)
	}
	return f, nil
}

func writeAudit(f *os.File, tool, cmd string) {
	if f == nil {
		return
	}
	line, _ := json.Marshal(map[string]string{"time": time.Now().UTC().Format(time.RFC3339), "tool": tool, "command": cmd})
	_, _ = f.Write(append(line, '\n'))
}

const writeNote = " Dry run by default (server-side); pass apply=true to execute. Needs the namespace in K8S_AGENT_WRITE_NAMESPACES and K8S_AGENT_ALLOW_WRITES=true to apply. Ask the user before applying."

type RestartDeploymentInput struct {
	Deployment string `json:"deployment" jsonschema:"Deployment name"`
	Namespace  string `json:"namespace" jsonschema:"Kubernetes namespace"`
	Apply      bool   `json:"apply,omitempty" jsonschema:"Execute for real (default false = dry run)"`
}

type ScaleDeploymentInput struct {
	Deployment string `json:"deployment" jsonschema:"Deployment name"`
	Namespace  string `json:"namespace" jsonschema:"Kubernetes namespace"`
	Replicas   *int   `json:"replicas" jsonschema:"Target replica count, 0-50"`
	Apply      bool   `json:"apply,omitempty" jsonschema:"Execute for real (default false = dry run)"`
}

type RollbackDeploymentInput struct {
	Deployment string `json:"deployment" jsonschema:"Deployment name"`
	Namespace  string `json:"namespace" jsonschema:"Kubernetes namespace"`
	ToRevision int    `json:"to_revision,omitempty" jsonschema:"Revision to roll back to (default: previous)"`
	Apply      bool   `json:"apply,omitempty" jsonschema:"Execute for real (default false = dry run)"`
}

type DeletePodInput struct {
	Pod       string `json:"pod" jsonschema:"Pod name"`
	Namespace string `json:"namespace" jsonschema:"Kubernetes namespace"`
	Apply     bool   `json:"apply,omitempty" jsonschema:"Execute for real (default false = dry run)"`
}

type NodeInput struct {
	Node  string `json:"node" jsonschema:"Node name"`
	Apply bool   `json:"apply,omitempty" jsonschema:"Execute for real (default false = dry run)"`
}

type CheckDNSInput struct {
	Pod       string `json:"pod" jsonschema:"Pod to run the lookup from"`
	Namespace string `json:"namespace" jsonschema:"Kubernetes namespace"`
	Container string `json:"container,omitempty" jsonschema:"Container name"`
	Host      string `json:"host" jsonschema:"Hostname to resolve"`
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([-A-Za-z0-9.]{0,251}[A-Za-z0-9])?$`)

// WriteTools returns the mutating / active-probe tools. They are marked not read-only so model-driven
// loops (Registry.ReadOnly) never see them; the guard enforces namespaces, dry-run default and auditing.
func WriteTools(run CommandRunner, g WriteGuard) []Tool {
	run = orRunner(run)
	dep := map[string]ParameterSchema{"deployment": sp("Deployment name."), "namespace": sp("Namespace."), "apply": bp("Execute for real (default false = dry run).")}
	return []Tool{
		newTool("restart_deployment", "Rolling-restarts a Deployment (kubectl rollout restart)."+writeNote, false,
			objParams([]string{"deployment", "namespace"}, dep),
			func(ctx context.Context, in RestartDeploymentInput) (string, error) {
				ns, err := g.checkNamespace(in.Namespace, in.Apply)
				if err != nil {
					return "", err
				}
				name, err := requireName("deployment", in.Deployment)
				if err != nil {
					return "", err
				}
				return g.runWrite(ctx, run, "restart_deployment", in.Apply, "rollout", "restart", "deployment/"+name, "-n", ns)
			}),
		newTool("scale_deployment", "Scales a Deployment to 0-50 replicas."+writeNote, false,
			objParams([]string{"deployment", "namespace", "replicas"}, map[string]ParameterSchema{
				"deployment": sp("Deployment name."), "namespace": sp("Namespace."), "replicas": ip("Target replicas, 0-50."), "apply": bp("Execute for real (default false = dry run)."),
			}),
			func(ctx context.Context, in ScaleDeploymentInput) (string, error) {
				ns, err := g.checkNamespace(in.Namespace, in.Apply)
				if err != nil {
					return "", err
				}
				name, err := requireName("deployment", in.Deployment)
				if err != nil {
					return "", err
				}
				if in.Replicas == nil || *in.Replicas < 0 || *in.Replicas > 50 {
					return "", fmt.Errorf("replicas must be between 0 and 50")
				}
				return g.runWrite(ctx, run, "scale_deployment", in.Apply, "scale", "deployment/"+name, fmt.Sprintf("--replicas=%d", *in.Replicas), "-n", ns)
			}),
		newTool("rollback_deployment", "Rolls a Deployment back to its previous (or a given) revision."+writeNote, false,
			objParams([]string{"deployment", "namespace"}, map[string]ParameterSchema{
				"deployment": sp("Deployment name."), "namespace": sp("Namespace."), "to_revision": ip("Revision number (default previous)."), "apply": bp("Execute for real (default false = dry run)."),
			}),
			func(ctx context.Context, in RollbackDeploymentInput) (string, error) {
				ns, err := g.checkNamespace(in.Namespace, in.Apply)
				if err != nil {
					return "", err
				}
				name, err := requireName("deployment", in.Deployment)
				if err != nil {
					return "", err
				}
				args := []string{"rollout", "undo", "deployment/" + name, "-n", ns}
				if in.ToRevision > 0 {
					args = append(args, fmt.Sprintf("--to-revision=%d", in.ToRevision))
				}
				return g.runWrite(ctx, run, "rollback_deployment", in.Apply, args...)
			}),
		newTool("delete_pod", "Deletes one pod so its controller recreates it."+writeNote, false,
			objParams([]string{"pod", "namespace"}, map[string]ParameterSchema{"pod": sp("Pod name."), "namespace": sp("Namespace."), "apply": bp("Execute for real (default false = dry run).")}),
			func(ctx context.Context, in DeletePodInput) (string, error) {
				ns, err := g.checkNamespace(in.Namespace, in.Apply)
				if err != nil {
					return "", err
				}
				name, err := requireName("pod", in.Pod)
				if err != nil {
					return "", err
				}
				return g.runWrite(ctx, run, "delete_pod", in.Apply, "delete", "pod", name, "-n", ns, "--wait=false")
			}),
		newTool("cordon_node", "Marks a node unschedulable (kubectl cordon)."+writeNote, false,
			objParams([]string{"node"}, map[string]ParameterSchema{"node": sp("Node name."), "apply": bp("Execute for real (default false = dry run).")}),
			func(ctx context.Context, in NodeInput) (string, error) {
				return nodeWrite(ctx, run, g, "cordon_node", "cordon", in)
			}),
		newTool("uncordon_node", "Marks a node schedulable again (kubectl uncordon)."+writeNote, false,
			objParams([]string{"node"}, map[string]ParameterSchema{"node": sp("Node name."), "apply": bp("Execute for real (default false = dry run).")}),
			func(ctx context.Context, in NodeInput) (string, error) {
				return nodeWrite(ctx, run, g, "uncordon_node", "uncordon", in)
			}),
		newTool("check_dns", "Runs nslookup inside a pod (kubectl exec) to test in-cluster DNS. Active probe: needs the namespace allowlist and K8S_AGENT_ALLOW_WRITES=true.", false,
			objParams([]string{"pod", "namespace", "host"}, map[string]ParameterSchema{"pod": sp("Pod name."), "namespace": sp("Namespace."), "container": sp("Container name."), "host": sp("Hostname to resolve.")}),
			func(ctx context.Context, in CheckDNSInput) (string, error) {
				ns, err := g.checkNamespace(in.Namespace, true)
				if err != nil {
					return "", err
				}
				pod, err := requireName("pod", in.Pod)
				if err != nil {
					return "", err
				}
				if !hostRe.MatchString(in.Host) {
					return "", fmt.Errorf("invalid host %q", in.Host)
				}
				args := []string{"exec", pod, "-n", ns}
				if c, err := optName("container", in.Container); err != nil {
					return "", err
				} else if c != "" {
					args = append(args, "-c", c)
				}
				args = append(args, "--", "nslookup", in.Host)
				audit, err := g.openAudit()
				if err != nil {
					return "", err
				}
				if audit != nil {
					defer audit.Close()
				}
				writeAudit(audit, "check_dns", "kubectl "+strings.Join(args, " "))
				return kube(ctx, run, args...)
			}),
	}
}

func nodeWrite(ctx context.Context, run CommandRunner, g WriteGuard, tool, verb string, in NodeInput) (string, error) {
	if err := g.checkApply(in.Apply); err != nil {
		return "", err
	}
	if !g.Nodes {
		return "", fmt.Errorf("node tools are cluster-wide and need their own opt-in: set K8S_AGENT_WRITE_NODES=true")
	}
	node, err := requireName("node", in.Node)
	if err != nil {
		return "", err
	}
	return g.runWrite(ctx, run, tool, in.Apply, verb, node)
}

// ExtraReadTools returns the additional read-only diagnostic tools.
func ExtraReadTools(run CommandRunner) []Tool {
	return []Tool{
		NewGetPodResourcesTool(run),
		NewGetServiceEndpointsTool(run),
		NewGetPVCInfoTool(run),
		NewGetConfigRefsTool(run),
		NewGetNamespaceOverviewTool(run),
		NewGetWorkloadSpecTool(run),
		NewGetHPAStatusTool(run),
		NewGetNetworkPoliciesTool(run),
		NewGetIngressStatusTool(run),
		NewGetRecentChangesTool(run),
		NewQueryMetricsTool("", nil),
		NewFindSimilarIncidentsTool(""),
		NewGetCloudEventsTool(run),
		NewListCRDsTool(run),
		NewGetCustomResourceTool(run),
		NewFindUnhealthyCustomResourcesTool(run),
		NewGetOwnerChainTool(run),
	}
}

// NewDefaultRegistry returns every core and extra read tool, plus write tools when the guard has an allowlist.
func NewDefaultRegistry() *Registry {
	r := NewRegistry(
		NewGetPodLogsTool(),
		NewGetPodEventsTool(),
		NewGetPodStatusTool(),
		NewGetDeploymentHistoryTool(),
		NewGetNodeInfoTool(),
	)
	for _, t := range ExtraReadTools(nil) {
		r.Register(t)
	}
	if g := WriteGuardFromEnv(); g.Available() {
		for _, t := range WriteTools(nil, g) {
			r.Register(t)
		}
	}
	return r
}
