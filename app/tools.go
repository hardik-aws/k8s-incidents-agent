// Package app contains the ADK Go root agent and Kubernetes investigation tools.
package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"google.golang.org/adk/v2/agent"

	"github.com/hardikshah/k8s-incidents-agent/internal/investigator"
	"github.com/hardikshah/k8s-incidents-agent/internal/model"
	"github.com/hardikshah/k8s-incidents-agent/internal/report"
	"github.com/hardikshah/k8s-incidents-agent/internal/tools"
)

// reportsDir is the only directory report files may be written to.
var reportsDir = "reports"

var safeFilenameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// GetPodLogsArgs defines input parameters for the ADK get_pod_logs tool.
type GetPodLogsArgs struct {
	Pod       string `json:"pod" jsonschema:"Name of the Kubernetes pod to fetch logs from"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace of the pod"`
	Container string `json:"container,omitempty" jsonschema:"Optional container name inside the pod"`
	Previous  bool   `json:"previous,omitempty" jsonschema:"Set true to fetch logs from the previous terminated container"`
	TailLines int    `json:"tail_lines,omitempty" jsonschema:"Number of recent log lines to fetch (default 500)"`
	Since     string `json:"since,omitempty" jsonschema:"Relative duration such as 15m or 1h"`
}

// CommandOutputResult returns raw tool text output to the model.
type CommandOutputResult struct {
	Output string `json:"output"`
}

// GetPodEventsArgs defines input parameters for the ADK get_pod_events tool.
type GetPodEventsArgs struct {
	Pod           string `json:"pod" jsonschema:"Name of the Kubernetes pod to fetch events for"`
	Namespace     string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace of the pod"`
	FieldSelector string `json:"field_selector,omitempty" jsonschema:"Optional custom kubectl field selector"`
}

// GetDeploymentHistoryArgs defines input parameters for the ADK get_deployment_history tool.
type GetDeploymentHistoryArgs struct {
	Deployment string `json:"deployment,omitempty" jsonschema:"Deployment name (optional if pod is provided)"`
	Pod        string `json:"pod,omitempty" jsonschema:"Pod name used to resolve the owning controller when deployment is omitted"`
	Namespace  string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace of the workload"`
	Revision   int    `json:"revision,omitempty" jsonschema:"Optional specific rollout revision number"`
}

// GetNodeInfoArgs defines input parameters for the ADK get_node_info tool.
type GetNodeInfoArgs struct {
	Node      string `json:"node,omitempty" jsonschema:"Kubernetes node name to inspect (resolves from pod if omitted, or lists all nodes if both are omitted)"`
	Pod       string `json:"pod,omitempty" jsonschema:"Optional pod name used to resolve the hosting node"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace of the pod"`
}

// InvestigatePodArgs defines input parameters for full automated investigation + HTML report generation.
type InvestigatePodArgs struct {
	Pod            string `json:"pod" jsonschema:"Name of the Kubernetes pod to investigate"`
	Namespace      string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace of the pod"`
	Container      string `json:"container,omitempty" jsonschema:"Optional container name"`
	Deployment     string `json:"deployment,omitempty" jsonschema:"Optional Deployment name for rollout history"`
	Previous       bool   `json:"previous,omitempty" jsonschema:"Fetch previous container instance logs explicitly"`
	TailLines      int    `json:"tail_lines,omitempty" jsonschema:"Number of recent log lines to analyze (default 500)"`
	Since          string `json:"since,omitempty" jsonschema:"Relative log window such as 15m or 1h"`
	HTMLOutputPath string `json:"html_output_path,omitempty" jsonschema:"Optional file path for the generated HTML report (defaults to reports/<namespace>-<pod>-incident.html)"`
}

// InvestigatePodResult returns the formatted Markdown report and path to the generated HTML report.
type InvestigatePodResult struct {
	IncidentTitle  string `json:"incident_title"`
	Severity       string `json:"severity"`
	HTMLReportPath string `json:"html_report_path"`
	MarkdownReport string `json:"markdown_report"`
}

// GenerateHTMLReportArgs allows rendering a synthesized RCA report directly to a styled HTML file.
type GenerateHTMLReportArgs struct {
	Pod               string   `json:"pod" jsonschema:"Pod name investigated"`
	Namespace         string   `json:"namespace,omitempty" jsonschema:"Kubernetes namespace"`
	Deployment        string   `json:"deployment,omitempty" jsonschema:"Deployment name if known"`
	IncidentTitle     string   `json:"incident_title" jsonschema:"Short incident title"`
	Severity          string   `json:"severity" jsonschema:"Severity level: CRITICAL, HIGH, MEDIUM, LOW, or INFO"`
	RootCauseAnalysis string   `json:"root_cause_analysis" jsonschema:"Clear root cause explanation"`
	CausalChain       []string `json:"causal_chain,omitempty" jsonschema:"Ordered list of steps from root cause to observed symptom"`
	SupportingLines   []string `json:"supporting_lines,omitempty" jsonschema:"Key verbatim log or event lines supporting the RCA"`
	ImmediateFixes    []string `json:"immediate_fixes" jsonschema:"Actionable remediation steps"`
	VerificationSteps []string `json:"verification_steps,omitempty" jsonschema:"Commands or checks to confirm recovery"`
	PreventionSteps   []string `json:"prevention_steps" jsonschema:"Long-term safeguards to prevent recurrence"`
	DeploymentHistory string   `json:"deployment_history,omitempty" jsonschema:"Recent rollout or image version changes"`
	OutputPath        string   `json:"output_path,omitempty" jsonschema:"Target HTML file path (defaults to reports/<namespace>-<pod>-incident.html)"`
}

// GenerateHTMLReportResult returns the saved HTML file path.
type GenerateHTMLReportResult struct {
	HTMLReportPath string `json:"html_report_path"`
}

var (
	newPodLogsTool          = func() *tools.GetPodLogsTool { return tools.NewGetPodLogsTool() }
	newPodEventsTool        = func() *tools.GetPodEventsTool { return tools.NewGetPodEventsTool() }
	newDeployHistoryTool    = func() *tools.GetDeploymentHistoryTool { return tools.NewGetDeploymentHistoryTool() }
	newNodeInfoTool         = func() *tools.GetNodeInfoTool { return tools.NewGetNodeInfoTool() }
	newToolRegistryOverride *tools.Registry
)

func activeRegistry() *tools.Registry {
	if newToolRegistryOverride != nil {
		return newToolRegistryOverride
	}
	if fixturesDir := strings.TrimSpace(os.Getenv("K8S_FIXTURES_DIR")); fixturesDir != "" {
		return tools.NewFixtureRegistry(fixturesDir)
	}
	reg := tools.NewRegistry(
		newPodLogsTool(),
		newPodEventsTool(),
		tools.NewGetPodStatusTool(),
		newDeployHistoryTool(),
		newNodeInfoTool(),
	)
	for _, t := range tools.ExtraReadTools(nil) {
		reg.Register(t)
	}
	if g := tools.WriteGuardFromEnv(); g.Available() {
		for _, t := range tools.WriteTools(nil, g) {
			reg.Register(t)
		}
	}
	return reg
}

func unwrapContext(ctx agent.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func executeRegisteredTool(ctx agent.Context, toolName string, input any) (CommandOutputResult, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return CommandOutputResult{}, err
	}
	if raw, err = tools.SanitizeModelArgs(raw); err != nil {
		return CommandOutputResult{}, err
	}
	out, err := activeRegistry().Execute(unwrapContext(ctx), toolName, raw)
	if err != nil {
		return CommandOutputResult{}, err
	}
	return CommandOutputResult{Output: out}, nil
}

// GetPodLogs fetches logs from a Kubernetes pod via kubectl logs.
func GetPodLogs(ctx agent.Context, args GetPodLogsArgs) (CommandOutputResult, error) {
	return executeRegisteredTool(ctx, "get_pod_logs", tools.GetPodLogsInput{
		Pod:        args.Pod,
		Namespace:  args.Namespace,
		Container:  args.Container,
		Previous:   args.Previous,
		TailLines:  args.TailLines,
		Since:      args.Since,
		Timestamps: true,
	})
}

// GetPodEvents fetches Kubernetes events for a pod via kubectl get events.
func GetPodEvents(ctx agent.Context, args GetPodEventsArgs) (CommandOutputResult, error) {
	return executeRegisteredTool(ctx, "get_pod_events", tools.GetPodEventsInput{
		Pod:           args.Pod,
		Namespace:     args.Namespace,
		FieldSelector: args.FieldSelector,
	})
}

// GetDeploymentHistory fetches rollout revisions and recent ReplicaSet/image version changes.
func GetDeploymentHistory(ctx agent.Context, args GetDeploymentHistoryArgs) (CommandOutputResult, error) {
	return executeRegisteredTool(ctx, "get_deployment_history", tools.GetDeploymentHistoryInput{
		Deployment: args.Deployment,
		Pod:        args.Pod,
		Namespace:  args.Namespace,
		Revision:   args.Revision,
	})
}

// GetNodeInfo fetches Kubernetes node status, conditions, capacity, resource usage, and node events.
func GetNodeInfo(ctx agent.Context, args GetNodeInfoArgs) (CommandOutputResult, error) {
	return executeRegisteredTool(ctx, "get_node_info", tools.GetNodeInfoInput{
		Node:      args.Node,
		Pod:       args.Pod,
		Namespace: args.Namespace,
	})
}

// InvestigatePodAndGenerateReport runs the full investigation pipeline across all Kubernetes tools and writes an HTML report.
func InvestigatePodAndGenerateReport(ctx agent.Context, args InvestigatePodArgs) (InvestigatePodResult, error) {
	inv := investigator.NewAgent(investigator.Options{
		Target: model.TargetContext{
			Namespace:  args.Namespace,
			Pod:        args.Pod,
			Container:  args.Container,
			Deployment: args.Deployment,
		},
		Tools: activeRegistry(),
	})

	rep, err := inv.InvestigatePod(unwrapContext(ctx), tools.GetPodLogsInput{
		Pod:        args.Pod,
		Namespace:  args.Namespace,
		Container:  args.Container,
		Previous:   args.Previous,
		TailLines:  args.TailLines,
		Since:      args.Since,
		Timestamps: true,
	})
	if err != nil {
		return InvestigatePodResult{}, err
	}

	md, err := report.Format(rep, "markdown")
	if err != nil {
		return InvestigatePodResult{}, err
	}
	htmlContent, err := report.Format(rep, "html")
	if err != nil {
		return InvestigatePodResult{}, err
	}

	htmlPath := resolveHTMLPath(args.HTMLOutputPath, args.Namespace, args.Pod)
	if err := report.WriteFile(htmlPath, htmlContent); err != nil {
		return InvestigatePodResult{}, err
	}

	return InvestigatePodResult{
		IncidentTitle:  rep.IncidentTitle,
		Severity:       string(rep.Severity),
		HTMLReportPath: htmlPath,
		MarkdownReport: md,
	}, nil
}

// GenerateHTMLReport writes a styled HTML incident report from synthesized investigation findings.
func GenerateHTMLReport(_ agent.Context, args GenerateHTMLReportArgs) (GenerateHTMLReportResult, error) {
	sev := model.Severity(strings.ToUpper(strings.TrimSpace(args.Severity)))
	if sev == "" {
		sev = model.SeverityHigh
	}

	var evidence []model.Evidence
	for i, line := range args.SupportingLines {
		evidence = append(evidence, model.Evidence{
			RuleID:     "AI-EVIDENCE",
			LineNumber: i + 1,
			Level:      model.LevelError,
			Excerpt:    line,
			Reason:     "Supporting log or event excerpt cited during investigation",
		})
	}

	rep := model.InvestigationReport{
		IncidentTitle:    args.IncidentTitle,
		GeneratedAt:      time.Now().UTC(),
		InvestigatorMode: "adk-go-agent",
		Severity:         sev,
		Confidence:       0.90,
		Target: model.TargetContext{
			Namespace:  args.Namespace,
			Pod:        args.Pod,
			Deployment: args.Deployment,
			Source:     "get_pod_logs, get_pod_events, get_deployment_history",
		},
		RootCauseAnalysis: args.RootCauseAnalysis,
		CausalChain:       args.CausalChain,
		Evidence:          evidence,
		ImmediateFixes:    args.ImmediateFixes,
		VerificationSteps: args.VerificationSteps,
		PreventionSteps:   args.PreventionSteps,
		DeploymentHistory: args.DeploymentHistory,
	}

	htmlContent, err := report.Format(rep, "html")
	if err != nil {
		return GenerateHTMLReportResult{}, err
	}

	htmlPath := resolveHTMLPath(args.OutputPath, args.Namespace, args.Pod)
	if err := report.WriteFile(htmlPath, htmlContent); err != nil {
		return GenerateHTMLReportResult{}, err
	}

	return GenerateHTMLReportResult{HTMLReportPath: htmlPath}, nil
}

func resolveHTMLPath(explicit, namespace, pod string) string {
	if base := filepath.Base(strings.TrimSpace(explicit)); strings.TrimSpace(explicit) != "" && base != "." && base != string(filepath.Separator) {
		// Model-supplied paths are confined to reports/: only the file name is honored.
		return filepath.Join(reportsDir, sanitizeFilename(base))
	}
	parts := []string{}
	if ns := sanitizeFilename(namespace); ns != "" {
		parts = append(parts, ns)
	}
	if p := sanitizeFilename(pod); p != "" {
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		parts = append(parts, "k8s")
	}
	return filepath.Join(reportsDir, strings.Join(parts, "-")+"-incident.html")
}

func sanitizeFilename(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.Trim(safeFilenameRe.ReplaceAllString(s, "-"), "-")
}
