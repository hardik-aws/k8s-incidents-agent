package investigator

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/hardikshah/k8s-incidents-agent/internal/logs"
	"github.com/hardikshah/k8s-incidents-agent/internal/model"
	"github.com/hardikshah/k8s-incidents-agent/internal/tools"
)

// Enricher optionally refines an investigation report using an external LLM.
type Enricher interface {
	Name() string
	Enrich(ctx context.Context, report model.InvestigationReport, errorExcerpts []string) (*EnrichmentResult, error)
}

// ToolEnricher is an optional Enricher extension that can invoke registered tools (such as get_pod_logs).
type ToolEnricher interface {
	Enricher
	EnrichWithTools(ctx context.Context, report model.InvestigationReport, errorExcerpts []string, registry *tools.Registry) (*EnrichmentResult, error)
}

// EnrichmentResult holds optional AI-generated synthesis layered on top of deterministic findings.
type EnrichmentResult struct {
	RootCauseAnalysis string
	ImmediateFixes    []string
	PreventionSteps   []string
	Summary           string
}

// Options configures the investigation agent.
type Options struct {
	Target      model.TargetContext
	MaxEvidence int
	Enricher    Enricher
	Tools       *tools.Registry
}

// Agent investigates Kubernetes logs and builds an evidence-backed RCA report.
type Agent struct {
	rules []Rule
	opts  Options
}

// NewAgent creates an investigation agent with the default Kubernetes failure catalog and tools.
func NewAgent(opts Options) *Agent {
	if opts.MaxEvidence <= 0 {
		opts.MaxEvidence = 5
	}
	if opts.Tools == nil {
		opts.Tools = tools.NewDefaultRegistry()
	}
	return &Agent{
		rules: defaultRules(),
		opts:  opts,
	}
}

// InvestigatePod uses registered tools (get_pod_logs, get_pod_events, get_deployment_history) to fetch live pod diagnostics.
func (a *Agent) InvestigatePod(ctx context.Context, req tools.GetPodLogsInput) (model.InvestigationReport, error) {
	if strings.TrimSpace(req.Pod) == "" {
		return model.InvestigationReport{}, fmt.Errorf("pod name is required")
	}
	req.Timestamps = true

	// Work on a per-call copy so a reused Agent never leaks one pod's target into the next call.
	a = &Agent{rules: a.rules, opts: a.opts}
	if a.opts.Target.Pod == "" {
		a.opts.Target.Pod = req.Pod
	}
	if a.opts.Target.Namespace == "" {
		a.opts.Target.Namespace = req.Namespace
	}
	if a.opts.Target.Container == "" {
		a.opts.Target.Container = req.Container
	}

	var toolCalls []model.ToolCallRecord
	var allEntries []model.LogEntry
	var combinedSummary model.LogSummary
	var sources []string

	// Pod status first: authoritative kubelet state (exit codes, restarts, init/sidecar containers).
	var podStatusText string
	var podStatus tools.PodStatus
	if _, ok := a.opts.Tools.Get("get_pod_status"); ok {
		out, rec, err := a.invokeRawTool(ctx, "get_pod_status", tools.GetPodStatusInput{
			Pod: req.Pod, Namespace: req.Namespace, Kubeconfig: req.Kubeconfig, Context: req.Context,
		}, "pod phase, container states, restarts, exit codes")
		toolCalls = append(toolCalls, rec)
		if err == nil && strings.TrimSpace(out) != "" {
			podStatusText = strings.TrimSpace(out)
			podStatus = tools.ParsePodStatus(podStatusText)
			sources = append(sources, "tool:get_pod_status")
			if sig := podStatusSignals(podStatus); sig != "" {
				if ents, sum, perr := logs.Parse(strings.NewReader(sig), "get_pod_status"); perr == nil && len(ents) > 0 {
					appendEntries(&allEntries, &combinedSummary, ents, sum)
				}
			}
		}
	}

	// Decide which containers to pull logs from.
	type logTarget struct {
		container string
		restarted bool
	}
	targets := []logTarget{{container: req.Container}}
	if bad := unhealthyContainers(podStatus); len(bad) > 0 {
		if req.Container == "" && len(podStatus.Containers) > 1 {
			targets = targets[:0]
			for _, c := range bad {
				if len(targets) == 4 {
					break
				}
				targets = append(targets, logTarget{c.Name, c.Restarts > 0})
			}
		} else {
			for _, c := range bad {
				if c.Name == req.Container || req.Container == "" {
					targets[0].restarted = c.Restarts > 0
				}
			}
		}
	}

	var currentErr error
	for _, tgt := range targets {
		cReq := req
		cReq.Container = tgt.container
		label := "get_pod_logs"
		if tgt.container != "" && len(targets) > 1 {
			label = "get_pod_logs[" + tgt.container + "]"
		}

		entries, summary, rec, err := a.invokeLogTool(ctx, "get_pod_logs", cReq, "get_pod_logs", "primary container log fetch "+tgt.container)
		toolCalls = append(toolCalls, rec)
		if err != nil && currentErr == nil {
			currentErr = err
		}
		if err == nil && len(entries) > 0 {
			appendEntries(&allEntries, &combinedSummary, entries, summary)
			sources = append(sources, "tool:"+label)
		}

		// Probe previous container logs when the container restarted, or current logs failed, were empty, or showed no error.
		needPrevious := !req.Previous && (tgt.restarted || err != nil || len(entries) == 0 || (summary.FatalCount == 0 && summary.ErrorCount == 0))
		if needPrevious {
			pReq := cReq
			pReq.Previous = true
			pEntries, pSummary, pRec, pErr := a.invokeLogTool(ctx, "get_pod_logs", pReq, "get_pod_logs(previous=true)", "previous container instance probe "+tgt.container)
			toolCalls = append(toolCalls, pRec)
			if pErr == nil && len(pEntries) > 0 {
				appendEntries(&allEntries, &combinedSummary, pEntries, pSummary)
				sources = append(sources, "tool:"+label+"(previous)")
			}
		}
	}

	// Fetch pod-level Kubernetes events when get_pod_events is registered.
	var eventsErr error
	if _, hasEventsTool := a.opts.Tools.Get("get_pod_events"); hasEventsTool {
		evReq := tools.GetPodEventsInput{
			Pod:        req.Pod,
			Namespace:  req.Namespace,
			Kubeconfig: req.Kubeconfig,
			Context:    req.Context,
		}
		evEntries, evSummary, evRec, err := a.invokeLogTool(
			ctx, "get_pod_events", evReq, "get_pod_events", "pod Kubernetes events fetch",
		)
		eventsErr = err
		toolCalls = append(toolCalls, evRec)
		if err == nil && len(evEntries) > 0 {
			appendEntries(&allEntries, &combinedSummary, evEntries, evSummary)
			sources = append(sources, "tool:get_pod_events")
		}
	}

	// Fetch recent deployment/version rollout history when get_deployment_history is registered.
	var deploymentHistory string
	if _, hasHistoryTool := a.opts.Tools.Get("get_deployment_history"); hasHistoryTool {
		histReq := tools.GetDeploymentHistoryInput{
			Deployment: a.opts.Target.Deployment,
			Pod:        req.Pod,
			Namespace:  req.Namespace,
			Kubeconfig: req.Kubeconfig,
			Context:    req.Context,
		}
		histOut, histRec, err := a.invokeRawTool(
			ctx, "get_deployment_history", histReq, "recent deployment and pod version changes",
		)
		toolCalls = append(toolCalls, histRec)
		if err == nil && strings.TrimSpace(histOut) != "" {
			deploymentHistory = strings.TrimSpace(histOut)
			sources = append(sources, "tool:get_deployment_history")
		}
	}

	// Fetch host node conditions, capacity, and node events when get_node_info is registered.
	var nodeInfo string
	if _, hasNodeTool := a.opts.Tools.Get("get_node_info"); hasNodeTool {
		nodeReq := tools.GetNodeInfoInput{
			Node:       a.opts.Target.Node,
			Pod:        req.Pod,
			Namespace:  req.Namespace,
			Kubeconfig: req.Kubeconfig,
			Context:    req.Context,
		}
		nodeOut, nodeRec, err := a.invokeRawTool(
			ctx, "get_node_info", nodeReq, "node status, conditions, capacity, and events",
		)
		toolCalls = append(toolCalls, nodeRec)
		if err == nil && strings.TrimSpace(nodeOut) != "" {
			nodeInfo = strings.TrimSpace(nodeOut)
			sources = append(sources, "tool:get_node_info")
			if nodeSignals := extractNodeSignalLines(nodeInfo); nodeSignals != "" {
				if nodeEntries, nodeSummary, parseErr := logs.Parse(strings.NewReader(nodeSignals), "get_node_info"); parseErr == nil && len(nodeEntries) > 0 {
					appendEntries(&allEntries, &combinedSummary, nodeEntries, nodeSummary)
				}
			}
		}
	}

	if len(allEntries) == 0 {
		if currentErr != nil {
			return model.InvestigationReport{}, currentErr
		}
		if eventsErr != nil {
			return model.InvestigationReport{}, eventsErr
		}
		return model.InvestigationReport{}, fmt.Errorf("tools returned no logs or events for pod %q", req.Pod)
	}

	sourceLabel := strings.Join(mergeUnique(nil, sources), ", ")
	if a.opts.Target.Source == "" {
		a.opts.Target.Source = sourceLabel
	}
	combinedSummary.EventSource = sourceLabel

	return a.investigateWithContext(ctx, allEntries, combinedSummary, deploymentHistory, nodeInfo, podStatusText, toolCalls), nil
}

// extractNodeSignalLines filters node diagnostics down to active pressure/NotReady conditions and warning events
// so healthy "MemoryPressure False" / "DiskPressure False" lines do not trigger false-positive findings.
func extractNodeSignalLines(nodeOut string) string {
	var signals []string
	inEvents := false
	for _, rawLine := range strings.Split(nodeOut, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "=== ") {
			inEvents = strings.Contains(line, "Node Events")
			continue
		}
		if inEvents {
			if strings.Contains(line, "Warning") || strings.Contains(line, "NodeNotReady") || strings.Contains(line, "Eviction") {
				signals = append(signals, line)
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			switch fields[0] {
			case "MemoryPressure", "DiskPressure", "PIDPressure":
				if strings.EqualFold(fields[1], "True") || strings.EqualFold(fields[1], "Unknown") {
					signals = append(signals, "WARN node condition "+line)
				}
			case "Ready":
				if strings.EqualFold(fields[1], "False") || strings.EqualFold(fields[1], "Unknown") {
					signals = append(signals, "ERROR node condition "+line)
				}
			}
		}
		if strings.Contains(line, " NotReady ") {
			signals = append(signals, "ERROR node status "+line)
		}
	}
	return strings.Join(signals, "\n")
}

func (a *Agent) invokeRawTool(ctx context.Context, toolName string, input any, note string) (string, model.ToolCallRecord, error) {
	rawArgs, err := json.Marshal(input)
	if err != nil {
		return "", model.ToolCallRecord{}, err
	}

	rec := model.ToolCallRecord{
		Tool:      toolName,
		Arguments: string(rawArgs),
		Status:    "ok",
		Note:      note,
	}

	output, err := a.opts.Tools.Execute(ctx, toolName, rawArgs)
	if err != nil {
		rec.Status = "error: " + err.Error()
		return "", rec, err
	}

	rec.LinesRead = countNonEmptyLines(output)
	return output, rec, nil
}

func countNonEmptyLines(s string) int {
	n := 0
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

func (a *Agent) invokeLogTool(ctx context.Context, toolName string, input any, parseSource, note string) ([]model.LogEntry, model.LogSummary, model.ToolCallRecord, error) {
	output, rec, err := a.invokeRawTool(ctx, toolName, input, note)
	if err != nil {
		return nil, model.LogSummary{}, rec, err
	}

	entries, summary, parseErr := logs.Parse(strings.NewReader(output), parseSource)
	if parseErr != nil {
		rec.Status = "parse_error: " + parseErr.Error()
		return nil, model.LogSummary{}, rec, parseErr
	}

	rec.LinesRead = len(entries)
	return entries, summary, rec, nil
}

func appendEntries(allEntries *[]model.LogEntry, combined *model.LogSummary, next []model.LogEntry, nextSummary model.LogSummary) {
	offset := 0
	if len(*allEntries) > 0 {
		offset = (*allEntries)[len(*allEntries)-1].LineNumber
	}
	for i := range next {
		next[i].LineNumber += offset
	}
	*allEntries = append(*allEntries, next...)
	combined.Merge(nextSummary)
}

// Investigate executes the multi-step investigation workflow over parsed log entries.
func (a *Agent) Investigate(ctx context.Context, entries []model.LogEntry, summary model.LogSummary) model.InvestigationReport {
	return a.investigateWithContext(ctx, entries, summary, "", "", "", nil)
}

func (a *Agent) investigateWithContext(ctx context.Context, entries []model.LogEntry, summary model.LogSummary, deploymentHistory, nodeInfo, podStatus string, toolCalls []model.ToolCallRecord) model.InvestigationReport {
	findings, rankMap := a.evaluateRules(entries)
	if len(findings) == 0 {
		findings = a.buildFallbackFindings(entries)
	}

	sortFindingsByCausalOrder(findings, rankMap)

	report := a.synthesizeReport(findings, summary)
	report.DeploymentHistory = deploymentHistory
	report.NodeInfo = nodeInfo
	report.PodStatus = podStatus
	report.ToolCalls = toolCalls

	if a.opts.Enricher != nil {
		excerpts := collectErrorExcerpts(entries, 30)
		var res *EnrichmentResult
		var err error
		if toolEnricher, ok := a.opts.Enricher.(ToolEnricher); ok {
			res, err = toolEnricher.EnrichWithTools(ctx, report, excerpts, a.opts.Tools)
		} else {
			res, err = a.opts.Enricher.Enrich(ctx, report, excerpts)
		}
		if err != nil {
			report.LLMError = model.CutUTF8(err.Error(), 300)
		}
		if err == nil && res != nil {
			report.InvestigatorMode = "hybrid (" + a.opts.Enricher.Name() + " + rules)"
			if strings.TrimSpace(res.RootCauseAnalysis) != "" {
				report.RootCauseAnalysis = res.RootCauseAnalysis
			}
			if len(res.ImmediateFixes) > 0 {
				report.ImmediateFixes = mergeUnique(res.ImmediateFixes, report.ImmediateFixes)
			}
			if len(res.PreventionSteps) > 0 {
				report.PreventionSteps = mergeUnique(res.PreventionSteps, report.PreventionSteps)
			}
			report.LLMSummary = res.Summary
		}
	}

	return report
}

func (a *Agent) evaluateRules(entries []model.LogEntry) ([]model.Finding, map[string]int) {
	var findings []model.Finding
	rankMap := make(map[string]int, len(a.rules))

	for _, rule := range a.rules {
		rankMap[rule.ID] = rule.CausalRank
		var evidence []model.Evidence
		matchCount := 0
		seenLines := make(map[int]bool)

		for _, entry := range entries {
			reason, matched := matchEntry(rule, entry)
			if !matched {
				continue
			}
			matchCount++
			if !seenLines[entry.LineNumber] && len(evidence) < a.opts.MaxEvidence {
				seenLines[entry.LineNumber] = true
				evidence = append(evidence, model.Evidence{
					RuleID:     rule.ID,
					LineNumber: entry.LineNumber,
					Timestamp:  formatEntryTime(entry),
					Level:      entry.Level,
					Excerpt:    truncateText(entry.Raw, 220),
					Reason:     reason,
				})
			}
		}

		if matchCount == 0 {
			continue
		}

		confidence := math.Min(0.99, rule.BaseConfidence+math.Min(0.04, float64(matchCount-1)*0.01))
		findings = append(findings, model.Finding{
			ID:           rule.ID,
			Title:        rule.Title,
			Category:     rule.Category,
			Severity:     rule.Severity,
			Confidence:   math.Round(confidence*100) / 100,
			MatchCount:   matchCount,
			Summary:      rule.Summary,
			RootCause:    rule.RootCause,
			ImmediateFix: a.applyTargetPlaceholders(rule.ImmediateFix),
			Verification: a.applyTargetPlaceholders(rule.Verification),
			Prevention:   rule.Prevention,
			Evidence:     evidence,
		})
	}

	return findings, rankMap
}

func matchEntry(rule Rule, entry model.LogEntry) (string, bool) {
	text := entry.Message
	if entry.Raw != "" && entry.Raw != entry.Message {
		text = entry.Message + "\n" + entry.Raw
	}
	for _, p := range rule.Patterns {
		if p.re.MatchString(text) {
			return p.reason, true
		}
	}
	return "", false
}

func (a *Agent) buildFallbackFindings(entries []model.LogEntry) []model.Finding {
	var evidence []model.Evidence
	errorHits := 0

	for _, entry := range entries {
		if entry.Level == model.LevelFatal || entry.Level == model.LevelError || entry.Level == model.LevelWarn {
			errorHits++
			if len(evidence) < a.opts.MaxEvidence {
				evidence = append(evidence, model.Evidence{
					RuleID:     "K8S-GEN-000",
					LineNumber: entry.LineNumber,
					Timestamp:  formatEntryTime(entry),
					Level:      entry.Level,
					Excerpt:    truncateText(entry.Raw, 220),
					Reason:     fmt.Sprintf("Unclassified %s log entry", entry.Level),
				})
			}
		}
	}

	if errorHits == 0 {
		return []model.Finding{
			{
				ID:         "K8S-OK-000",
				Title:      "No Known Failure Signatures Detected",
				Category:   "Healthy / Insufficient Signal",
				Severity:   model.SeverityInfo,
				Confidence: 0.60,
				MatchCount: 0,
				Summary:    "No errors, warnings, or known Kubernetes failure signatures were found in the supplied logs.",
				RootCause:  "Logs appear healthy or the failure occurred outside the captured log window (e.g. previous container instance or kubelet events).",
				ImmediateFix: a.applyTargetPlaceholders([]string{
					"Collect previous container logs if the pod restarted: `kubectl logs <pod> -n <namespace> --previous`",
					"Inspect Kubernetes events alongside logs: `kubectl describe pod <pod> -n <namespace>`",
				}),
				Verification: a.applyTargetPlaceholders([]string{
					"Verify pod phase and readiness: `kubectl get pod <pod> -n <namespace>`",
				}),
				Prevention: []string{
					"Ensure applications emit structured JSON logs with explicit severity levels and correlation IDs.",
					"Archive pod events and previous container logs automatically on restart.",
				},
			},
		}
	}

	return []model.Finding{
		{
			ID:         "K8S-GEN-000",
			Title:      "Unclassified Application Errors Detected",
			Category:   "Application Error",
			Severity:   model.SeverityMedium,
			Confidence: 0.55,
			MatchCount: errorHits,
			Summary:    fmt.Sprintf("Detected %d warning/error log entries that do not match a standard Kubernetes infrastructure signature.", errorHits),
			RootCause:  "Likely application-level exception, business-logic failure, or custom runtime error outside standard kubelet/network signatures.",
			ImmediateFix: a.applyTargetPlaceholders([]string{
				"Review the extracted error lines and stack traces in the Supporting Evidence section.",
				"Correlate timestamps with recent deployments or config changes: `kubectl rollout history deployment -n <namespace>`",
				"Inspect pod events for infrastructure context: `kubectl describe pod <pod> -n <namespace>`",
			}),
			Verification: a.applyTargetPlaceholders([]string{
				"Tail live logs after applying a patch or rollback: `kubectl logs -f <pod> -n <namespace>`",
			}),
			Prevention: []string{
				"Add structured error codes and contextual fields (request_id, dependency, status_code) to application error logs.",
				"Add custom rules or enable LLM enrichment (`GEMINI_API_KEY` / `OPENAI_API_KEY`) for domain-specific error synthesis.",
			},
			Evidence: evidence,
		},
	}
}

func sortFindingsByCausalOrder(findings []model.Finding, rankMap map[string]int) {
	sort.SliceStable(findings, func(i, j int) bool {
		ri := rankMap[findings[i].ID]
		rj := rankMap[findings[j].ID]
		if ri != rj {
			return ri > rj
		}
		// Equal rank: the signal that appeared first is more likely the cause.
		if ti, tj := earliestEvidence(findings[i]), earliestEvidence(findings[j]); !ti.IsZero() && !tj.IsZero() && !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if findings[i].Confidence != findings[j].Confidence {
			return findings[i].Confidence > findings[j].Confidence
		}
		return findings[i].MatchCount > findings[j].MatchCount
	})
}

func (a *Agent) synthesizeReport(findings []model.Finding, summary model.LogSummary) model.InvestigationReport {
	primary := findings[0]
	var causalChain []string
	var allEvidence []model.Evidence
	var fixes []string
	var verifications []string
	var preventions []string

	for _, f := range findings {
		causalChain = append(causalChain, f.Title)
		allEvidence = append(allEvidence, f.Evidence...)
		fixes = mergeUnique(fixes, f.ImmediateFix)
		verifications = mergeUnique(verifications, f.Verification)
		preventions = mergeUnique(preventions, f.Prevention)
	}

	rca := primary.RootCause
	if len(findings) > 1 {
		var contributing []string
		for _, f := range findings[1:] {
			contributing = append(contributing, fmt.Sprintf("%s (%d matches)", f.Title, f.MatchCount))
		}
		rca = fmt.Sprintf("%s Downstream/contributing signals observed: %s.", primary.RootCause, strings.Join(contributing, "; "))
	}

	// Name the concrete log line behind the generic rule text, so the RCA is not boilerplate.
	if len(primary.Evidence) > 0 {
		rca += fmt.Sprintf(" Key evidence: %q.", truncateText(strings.TrimSpace(primary.Evidence[0].Excerpt), 200))
	}

	return model.InvestigationReport{
		IncidentTitle:     primary.Title,
		GeneratedAt:       time.Now().UTC(),
		InvestigatorMode:  "deterministic-rules",
		Severity:          highestSeverity(findings),
		Confidence:        primary.Confidence,
		Target:            a.opts.Target,
		LogSummary:        summary,
		RootCauseAnalysis: rca,
		CausalChain:       causalChain,
		Findings:          findings,
		Evidence:          allEvidence,
		ImmediateFixes:    fixes,
		VerificationSteps: verifications,
		PreventionSteps:   preventions,
	}
}

func (a *Agent) applyTargetPlaceholders(lines []string) []string {
	pod := a.opts.Target.Pod
	if pod == "" {
		pod = "<pod>"
	}
	ns := a.opts.Target.Namespace
	if ns == "" {
		ns = "<namespace>"
	}

	out := make([]string, len(lines))
	for i, line := range lines {
		replaced := strings.ReplaceAll(line, "<pod>", pod)
		replaced = strings.ReplaceAll(replaced, "<namespace>", ns)
		out[i] = replaced
	}
	return out
}

func highestSeverity(findings []model.Finding) model.Severity {
	order := map[model.Severity]int{
		model.SeverityCritical: 5,
		model.SeverityHigh:     4,
		model.SeverityMedium:   3,
		model.SeverityLow:      2,
		model.SeverityInfo:     1,
	}
	best := model.SeverityInfo
	for _, f := range findings {
		if order[f.Severity] > order[best] {
			best = f.Severity
		}
	}
	return best
}

func mergeUnique(base, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	var out []string
	for _, item := range base {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	for _, item := range extra {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}

func formatEntryTime(entry model.LogEntry) string {
	if entry.Timestamp != nil {
		return entry.Timestamp.UTC().Format(time.RFC3339)
	}
	return entry.RawTime
}

func truncateText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return model.CutUTF8(s, maxLen-3) + "..."
}

func collectErrorExcerpts(entries []model.LogEntry, limit int) []string {
	var out []string
	for _, e := range entries {
		if e.Level == model.LevelFatal || e.Level == model.LevelError || e.Level == model.LevelWarn {
			out = append(out, fmt.Sprintf("L%d [%s]: %s", e.LineNumber, e.Level, truncateText(e.Raw, 300)))
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func earliestEvidence(f model.Finding) time.Time {
	var best time.Time
	for _, e := range f.Evidence {
		if ts, err := time.Parse(time.RFC3339, e.Timestamp); err == nil && (best.IsZero() || ts.Before(best)) {
			best = ts
		}
	}
	return best
}
