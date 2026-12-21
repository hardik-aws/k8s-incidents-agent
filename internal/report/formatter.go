package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hardikshah/k8s-incidents-agent/internal/model"
)

// Format renders an InvestigationReport in "markdown", "html", or "json".
func Format(r model.InvestigationReport, format string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "md", "markdown":
		return formatMarkdown(r), nil
	case "html", "htm":
		return formatHTML(r)
	case "json":
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return "", fmt.Errorf("marshal report json: %w", err)
		}
		return string(data) + "\n", nil
	default:
		return "", fmt.Errorf("unsupported output format %q (use markdown, html, or json)", format)
	}
}

func formatMarkdown(r model.InvestigationReport) string {
	var b strings.Builder

	b.WriteString(fmt.Sprintf("# Kubernetes Incident Investigation Report: %s\n\n", r.IncidentTitle))
	b.WriteString("| Field | Value |\n|---|---|\n")
	b.WriteString(fmt.Sprintf("| **Severity** | `%s` |\n", r.Severity))
	b.WriteString(fmt.Sprintf("| **Confidence** | %.0f%% |\n", r.Confidence*100))
	b.WriteString(fmt.Sprintf("| **Mode** | `%s` |\n", r.InvestigatorMode))
	if r.LLMError != "" {
		b.WriteString(fmt.Sprintf("| **LLM enrichment** | failed: %s |\n", escapeTableCell(r.LLMError)))
	}
	b.WriteString(fmt.Sprintf("| **Generated At** | `%s` |\n", r.GeneratedAt.UTC().Format(time.RFC3339)))

	if r.Target.Namespace != "" || r.Target.Pod != "" || r.Target.Deployment != "" || r.Target.Node != "" || r.Target.Source != "" {
		b.WriteString(fmt.Sprintf("| **Target** | namespace=`%s`, pod=`%s`, container=`%s`, deployment=`%s`, node=`%s` |\n",
			fallbackStr(r.Target.Namespace, "unspecified"),
			fallbackStr(r.Target.Pod, "unspecified"),
			fallbackStr(r.Target.Container, "default"),
			fallbackStr(r.Target.Deployment, "auto"),
			fallbackStr(r.Target.Node, "auto"),
		))
		if r.Target.Source != "" {
			b.WriteString(fmt.Sprintf("| **Sources** | `%s` |\n", escapeTableCell(r.Target.Source)))
		}
	}

	b.WriteString("\n## 1. Log Overview\n\n")
	b.WriteString(fmt.Sprintf("- **Total Non-Empty Lines:** %d\n", r.LogSummary.TotalLines))
	b.WriteString(fmt.Sprintf("- **Severity Breakdown:** %d fatal, %d error, %d warning\n",
		r.LogSummary.FatalCount, r.LogSummary.ErrorCount, r.LogSummary.WarnCount))
	if r.LogSummary.FirstSeen != nil && r.LogSummary.LastSeen != nil {
		b.WriteString(fmt.Sprintf("- **Observed Window:** `%s` -> `%s`\n",
			r.LogSummary.FirstSeen.UTC().Format(time.RFC3339),
			r.LogSummary.LastSeen.UTC().Format(time.RFC3339)))
	}

	b.WriteString("\n## 2. Root Cause Analysis (RCA)\n\n")
	b.WriteString(r.RootCauseAnalysis + "\n")
	if r.LLMSummary != "" {
		b.WriteString("\n> **AI Synthesis:** " + r.LLMSummary + "\n")
	}
	if len(r.CausalChain) > 1 {
		b.WriteString("\n**Causal Chain:** " + strings.Join(r.CausalChain, " -> ") + "\n")
	}

	b.WriteString("\n## 3. Supporting Evidence\n\n")
	if len(r.Evidence) == 0 {
		b.WriteString("_No error/warning lines matched specific failure signatures._\n")
	} else {
		for _, ev := range r.Evidence {
			ts := ev.Timestamp
			if ts == "" {
				ts = "no-ts"
			}
			b.WriteString(fmt.Sprintf("- **Line %d** (`%s`, `%s`, `%s`): %s\n\n",
				ev.LineNumber, ev.RuleID, ev.Level, ts, ev.Reason))
			b.WriteString("  ```text\n  " + strings.ReplaceAll(ev.Excerpt, "\n", "\n  ") + "\n  ```\n")
		}
	}

	b.WriteString("\n## 4. Detected Findings\n\n")
	for i, f := range r.Findings {
		b.WriteString(fmt.Sprintf("%d. **[%s] %s** (`%s`, confidence %.0f%%, %d matches)\n   - %s\n",
			i+1, f.Severity, f.Title, f.ID, f.Confidence*100, f.MatchCount, f.Summary))
	}

	writeBulletSection(&b, "5. Immediate Fix & Remediation", r.ImmediateFixes)
	writeBulletSection(&b, "6. Verification Steps", r.VerificationSteps)
	writeBulletSection(&b, "7. Prevention for Next Time", r.PreventionSteps)

	if r.DeploymentHistory != "" {
		b.WriteString("\n## 8. Recent Deployment & Version Changes\n\n```text\n")
		b.WriteString(strings.TrimSpace(r.DeploymentHistory))
		b.WriteString("\n```\n")
	}

	if r.PodStatus != "" {
		b.WriteString("\n## 8b. Pod & Container Status\n\n```text\n")
		b.WriteString(strings.TrimSpace(r.PodStatus))
		b.WriteString("\n```\n")
	}

	if r.NodeInfo != "" {
		b.WriteString("\n## 9. Node Diagnostics\n\n```text\n")
		b.WriteString(strings.TrimSpace(r.NodeInfo))
		b.WriteString("\n```\n")
	}

	if len(r.ToolCalls) > 0 {
		b.WriteString("\n## 10. Tools Invoked\n\n")
		b.WriteString("| Tool | Status | Lines Read | Note | Arguments |\n|---|---|---:|---|---|\n")
		for _, tc := range r.ToolCalls {
			b.WriteString(fmt.Sprintf("| `%s` | %s | %d | %s | `%s` |\n",
				escapeTableCell(tc.Tool),
				escapeTableCell(tc.Status),
				tc.LinesRead,
				escapeTableCell(fallbackStr(tc.Note, "-")),
				escapeTableCell(tc.Arguments),
			))
		}
	}

	return b.String()
}

func writeBulletSection(b *strings.Builder, heading string, items []string) {
	b.WriteString("\n## " + heading + "\n\n")
	if len(items) == 0 {
		b.WriteString("_None._\n")
		return
	}
	for i, item := range items {
		b.WriteString(fmt.Sprintf("%d. %s\n", i+1, item))
	}
}

func escapeTableCell(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return s
}

func fallbackStr(val, def string) string {
	if strings.TrimSpace(val) == "" {
		return def
	}
	return val
}

// WriteFile writes content to path, creating parent directories.
func WriteFile(path, content string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
	}
	return os.WriteFile(path, []byte(content), 0o644)
}
