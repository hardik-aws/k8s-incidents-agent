package model

import "time"

// Severity indicates the operational impact of an incident or finding.
type Severity string

const (
	SeverityCritical Severity = "CRITICAL"
	SeverityHigh     Severity = "HIGH"
	SeverityMedium   Severity = "MEDIUM"
	SeverityLow      Severity = "LOW"
	SeverityInfo     Severity = "INFO"
)

// Level represents normalized log severity.
type Level string

const (
	LevelFatal   Level = "FATAL"
	LevelError   Level = "ERROR"
	LevelWarn    Level = "WARN"
	LevelInfo    Level = "INFO"
	LevelDebug   Level = "DEBUG"
	LevelUnknown Level = "UNKNOWN"
)

// TargetContext carries optional metadata about the investigated Kubernetes workload.
type TargetContext struct {
	Namespace  string `json:"namespace,omitempty"`
	Pod        string `json:"pod,omitempty"`
	Container  string `json:"container,omitempty"`
	Deployment string `json:"deployment,omitempty"`
	Node       string `json:"node,omitempty"`
	Source     string `json:"source,omitempty"`
}

// LogEntry represents a single parsed line from pod logs or Kubernetes events.
type LogEntry struct {
	LineNumber int               `json:"line_number"`
	Timestamp  *time.Time        `json:"timestamp,omitempty"`
	RawTime    string            `json:"raw_time,omitempty"`
	Level      Level             `json:"level"`
	Source     string            `json:"source,omitempty"`
	Message    string            `json:"message"`
	Raw        string            `json:"raw"`
	Fields     map[string]string `json:"fields,omitempty"`
}

// LogSummary captures aggregate statistics over the ingested logs.
type LogSummary struct {
	TotalLines  int        `json:"total_lines"`
	FatalCount  int        `json:"fatal_count"`
	ErrorCount  int        `json:"error_count"`
	WarnCount   int        `json:"warn_count"`
	FirstSeen   *time.Time `json:"first_seen,omitempty"`
	LastSeen    *time.Time `json:"last_seen,omitempty"`
	EventSource string     `json:"event_source,omitempty"`
}

// Evidence links a conclusion back to a concrete line in the input logs.
type Evidence struct {
	RuleID     string `json:"rule_id"`
	LineNumber int    `json:"line_number"`
	Timestamp  string `json:"timestamp,omitempty"`
	Level      Level  `json:"level"`
	Excerpt    string `json:"excerpt"`
	Reason     string `json:"reason"`
}

// Finding represents a matched failure hypothesis with its RCA and remediation guidance.
type Finding struct {
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	Category     string     `json:"category"`
	Severity     Severity   `json:"severity"`
	Confidence   float64    `json:"confidence"`
	MatchCount   int        `json:"match_count"`
	Summary      string     `json:"summary"`
	RootCause    string     `json:"root_cause"`
	ImmediateFix []string   `json:"immediate_fix"`
	Verification []string   `json:"verification"`
	Prevention   []string   `json:"prevention"`
	Evidence     []Evidence `json:"evidence"`
}

// ToolCallRecord records a tool invocation performed by the agent during investigation.
type ToolCallRecord struct {
	Tool      string `json:"tool"`
	Arguments string `json:"arguments"`
	Status    string `json:"status"`
	LinesRead int    `json:"lines_read"`
	Note      string `json:"note,omitempty"`
}

// InvestigationReport is the complete structured output produced by the agent.
type InvestigationReport struct {
	IncidentTitle     string           `json:"incident_title"`
	GeneratedAt       time.Time        `json:"generated_at"`
	InvestigatorMode  string           `json:"investigator_mode"`
	Severity          Severity         `json:"severity"`
	Confidence        float64          `json:"confidence"`
	Target            TargetContext    `json:"target"`
	ToolCalls         []ToolCallRecord `json:"tool_calls,omitempty"`
	DeploymentHistory string           `json:"deployment_history,omitempty"`
	PodStatus         string           `json:"pod_status,omitempty"`
	NodeInfo          string           `json:"node_info,omitempty"`
	LogSummary        LogSummary       `json:"log_summary"`
	RootCauseAnalysis string           `json:"root_cause_analysis"`
	CausalChain       []string         `json:"causal_chain,omitempty"`
	Findings          []Finding        `json:"findings"`
	Evidence          []Evidence       `json:"supporting_evidence"`
	ImmediateFixes    []string         `json:"immediate_fixes"`
	VerificationSteps []string         `json:"verification_steps"`
	PreventionSteps   []string         `json:"prevention_steps"`
	LLMSummary        string           `json:"llm_summary,omitempty"`
	LLMError          string           `json:"llm_error,omitempty"`
}
