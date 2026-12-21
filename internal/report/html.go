package report

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"regexp"
	"strings"
	"time"

	"github.com/hardikshah/k8s-incidents-agent/internal/model"
)

var inlineCodeRe = regexp.MustCompile("`([^`]+)`")

type htmlViewModel struct {
	Report          model.InvestigationReport
	GeneratedAtStr  string
	ConfidencePct   int
	SeverityClass   string
	ObservedWindow  string
	FindingsCount   int
	TargetNamespace string
	TargetPod       string
	TargetContainer string
	TargetDeploy    string
	TargetNode      string
	TargetSource    string
	DeploymentRows  []string
	HasInlineFixes  bool
}

func formatHTML(r model.InvestigationReport) (string, error) {
	tmpl, err := template.New("incident_report").Funcs(template.FuncMap{
		"severityBadge": severityClass,
		"levelBadge":    levelClass,
		"renderInline":  renderInlineHTML,
		"fallback":      fallbackStr,
		"add1":          func(i int) int { return i + 1 },
		"pct":           func(f float64) int { return int(f*100 + 0.5) },
	}).Parse(htmlReportTemplate)
	if err != nil {
		return "", fmt.Errorf("parse html template: %w", err)
	}

	window := "Not observed"
	if r.LogSummary.FirstSeen != nil && r.LogSummary.LastSeen != nil {
		window = r.LogSummary.FirstSeen.UTC().Format("2006-01-02 15:04:05 UTC") +
			" -> " +
			r.LogSummary.LastSeen.UTC().Format("2006-01-02 15:04:05 UTC")
	}

	vm := htmlViewModel{
		Report:          r,
		GeneratedAtStr:  r.GeneratedAt.UTC().Format(time.RFC3339),
		ConfidencePct:   int(r.Confidence*100 + 0.5),
		SeverityClass:   severityClass(r.Severity),
		ObservedWindow:  window,
		FindingsCount:   len(r.Findings),
		TargetNamespace: fallbackStr(r.Target.Namespace, "unspecified"),
		TargetPod:       fallbackStr(r.Target.Pod, "unspecified"),
		TargetContainer: fallbackStr(r.Target.Container, "default"),
		TargetDeploy:    fallbackStr(r.Target.Deployment, "auto / none"),
		TargetNode:      fallbackStr(r.Target.Node, "auto / none"),
		TargetSource:    fallbackStr(r.Target.Source, "logs"),
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, vm); err != nil {
		return "", fmt.Errorf("render html report: %w", err)
	}
	return buf.String(), nil
}

func severityClass(s model.Severity) string {
	switch s {
	case model.SeverityCritical:
		return "sev-critical"
	case model.SeverityHigh:
		return "sev-high"
	case model.SeverityMedium:
		return "sev-medium"
	case model.SeverityLow:
		return "sev-low"
	default:
		return "sev-info"
	}
}

func levelClass(l model.Level) string {
	switch l {
	case model.LevelFatal:
		return "lvl-fatal"
	case model.LevelError:
		return "lvl-error"
	case model.LevelWarn:
		return "lvl-warn"
	default:
		return "lvl-info"
	}
}

// renderInlineHTML escapes text safely and converts backticked command snippets into <code> tags with copy buttons.
func renderInlineHTML(text string) template.HTML {
	var out strings.Builder
	last := 0
	matches := inlineCodeRe.FindAllStringSubmatchIndex(text, -1)
	for _, m := range matches {
		out.WriteString(template.HTMLEscapeString(text[last:m[0]]))
		code := text[m[2]:m[3]]
		escapedCode := template.HTMLEscapeString(code)
		out.WriteString(`<code class="inline-cmd">`)
		out.WriteString(escapedCode)
		out.WriteString(`</code>`)
		last = m[1]
	}
	out.WriteString(template.HTMLEscapeString(text[last:]))
	return template.HTML(out.String())
}

const htmlReportTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <meta name="color-scheme" content="light dark" />
  <meta name="supported-color-schemes" content="light dark" />
  <title>K8s incident report: {{.Report.IncidentTitle}}</title>
  <style>
    body { margin: 0; padding: 24px 12px 48px; background: #f4f4f2; color: #1c1f24;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
      font-size: 15px; line-height: 1.55; -webkit-text-size-adjust: 100%; }
    .wrap { max-width: 680px; margin: 0 auto; }
    .mono, code, pre, .pill { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace; }
    .card { background: #ffffff; border: 1px solid #e3e3df; border-radius: 12px; margin: 0 0 16px; }
    .pad { padding: 20px 24px; }
    .rail { height: 4px; border-radius: 12px 12px 0 0; }
    .rail-sev-critical { background: #b42318; }
    .rail-sev-high { background: #c2570c; }
    .rail-sev-medium { background: #b88a00; }
    .rail-sev-low { background: #2f8f4e; }
    .rail-sev-info { background: #3b6ea8; }
    .kicker { margin: 0 0 4px; font-size: 13px; color: #5b616b; }
    h1 { margin: 0 0 12px; font-size: 24px; line-height: 1.25; font-weight: 600; letter-spacing: 0; }
    h2 { margin: 0 0 12px; font-size: 17px; line-height: 1.3; font-weight: 600; }
    h2 .num { display: inline-block; min-width: 24px; margin-right: 4px; color: #5b616b; font-weight: 400;
      font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 13px; }
    .badge { display: inline-block; padding: 2px 10px; border-radius: 6px; font-size: 13px; font-weight: 600; margin: 0 4px 4px 0; }
    .sev-critical { color: #912018; background: #fde8e6; }
    .sev-high { color: #93370d; background: #fdecd8; }
    .sev-medium { color: #6b4e00; background: #fbf0c4; }
    .sev-low { color: #14532d; background: #dcf3e4; }
    .sev-info { color: #1e3a5f; background: #e3ecf8; }
    .lvl-fatal { color: #912018; background: #fde8e6; }
    .lvl-error { color: #93370d; background: #fdecd8; }
    .lvl-warn { color: #6b4e00; background: #fbf0c4; }
    .lvl-info { color: #1e3a5f; background: #e3ecf8; }
    .pill { display: inline-block; padding: 1px 6px; border: 1px solid #e3e3df; border-radius: 4px; font-size: 12px; color: #3a3f47; }
    table { border-collapse: collapse; width: 100%; }
    .meta td { padding: 4px 0; font-size: 14px; vertical-align: top; }
    .meta td.k { width: 112px; color: #5b616b; }
    .meta { border-top: 1px solid #e3e3df; margin-top: 8px; }
    .meta tr:first-child td { padding-top: 12px; }
    .stats td { width: 20%; padding: 16px 12px; border-right: 1px solid #e3e3df; vertical-align: top; }
    .stats td:last-child { border-right: 0; }
    .stats .n { font-size: 24px; line-height: 1.2; font-weight: 600; font-variant-numeric: tabular-nums; }
    .stats .l { font-size: 13px; color: #5b616b; }
    .stats .n.fatal { color: #b42318; }
    .stats .n.err { color: #c2570c; }
    .stats .n.warn { color: #8a6500; }
    .rca { margin: 0; padding: 12px 16px; background: #f4f4f2; border-left: 4px solid #1c1f24; border-radius: 4px; font-size: 16px; }
    .note { margin: 12px 0 0; font-size: 14px; color: #3a3f47; }
    .chain { margin: 12px 0 0; font-size: 14px; }
    .chain .step { display: inline-block; padding: 2px 8px; border: 1px solid #e3e3df; border-radius: 6px; margin: 2px 0; }
    .chain .sep { color: #5b616b; padding: 0 4px; }
    .item { padding: 12px 0; border-top: 1px solid #e3e3df; }
    .item:first-of-type { border-top: 0; padding-top: 0; }
    .item .head { font-size: 14px; margin: 0 0 8px; }
    .item .title { font-weight: 600; }
    .muted { color: #5b616b; font-size: 14px; }
    pre { margin: 0; padding: 8px 12px; background: #f4f4f2; border: 1px solid #e3e3df; border-radius: 8px;
      font-size: 13px; line-height: 1.5; white-space: pre-wrap; word-break: break-word; overflow-x: auto; }
    code.inline-cmd { padding: 1px 5px; background: #f4f4f2; border: 1px solid #e3e3df; border-radius: 4px; font-size: 13px; word-break: break-word; }
    ol.steps { margin: 0; padding-left: 20px; }
    ol.steps li { margin: 0 0 8px; padding-left: 4px; }
    ol.steps li:last-child { margin-bottom: 0; }
    .tools th { text-align: left; font-weight: 500; font-size: 13px; color: #5b616b; padding: 0 8px 8px 0; }
    .tools td { padding: 8px 8px 8px 0; border-top: 1px solid #e3e3df; font-size: 13px; vertical-align: top; word-break: break-word; }
    .foot { text-align: center; font-size: 13px; color: #5b616b; margin-top: 8px; }
    @media (max-width: 520px) {
      .pad { padding: 16px; }
      .stats td { display: block; width: auto; border-right: 0; border-bottom: 1px solid #e3e3df; padding: 8px 12px; }
      .meta td.k { width: 88px; }
      .tools th:nth-child(n+4), .tools td:nth-child(n+4) { display: none; }
    }
    @media (prefers-color-scheme: dark) {
      body { background: #121417; color: #e6e8eb; }
      .card { background: #1a1d21; border-color: #2c3036; }
      .kicker, .muted, .meta td.k, .stats .l, h2 .num, .chain .sep, .foot, .tools th { color: #9aa1ab; }
      .note, .pill { color: #c9cdd3; }
      .pill, .chain .step, .meta, .item, .tools td, .stats td { border-color: #2c3036; }
      .rca { background: #121417; border-left-color: #e6e8eb; }
      pre, code.inline-cmd { background: #121417; border-color: #2c3036; }
      .sev-critical, .lvl-fatal { color: #ffb4ab; background: #4a1a16; }
      .sev-high, .lvl-error { color: #ffc999; background: #47260c; }
      .sev-medium, .lvl-warn { color: #f5dd8a; background: #3e3208; }
      .sev-low { color: #9fe0b5; background: #15391f; }
      .sev-info, .lvl-info { color: #aecbee; background: #1c2f48; }
      .stats .n.fatal { color: #ff8a7e; }
      .stats .n.err { color: #ffa65c; }
      .stats .n.warn { color: #e8c24d; }
    }
    @media print {
      body { background: #fff; padding: 0; }
      .card { break-inside: avoid; }
    }
  </style>
</head>
<body>
<div class="wrap">

  <div class="card">
    <div class="rail rail-{{.SeverityClass}}"></div>
    <div class="pad">
      <p class="kicker">Kubernetes Incident Investigation Report</p>
      <h1>{{.Report.IncidentTitle}}</h1>
      <div>
        <span class="badge {{.SeverityClass}}">{{.Report.Severity}}</span>
        <span class="badge sev-info">Confidence {{.ConfidencePct}}%</span>
        <span class="pill">{{.Report.InvestigatorMode}}</span>
      </div>
      <table class="meta" role="presentation">
        <tr><td class="k">Namespace</td><td>{{.TargetNamespace}}</td></tr>
        <tr><td class="k">Pod</td><td>{{.TargetPod}}</td></tr>
        <tr><td class="k">Container</td><td>{{.TargetContainer}}</td></tr>
        <tr><td class="k">Deployment</td><td>{{.TargetDeploy}}</td></tr>
        <tr><td class="k">Node</td><td>{{.TargetNode}}</td></tr>
        <tr><td class="k">Window</td><td>{{.ObservedWindow}}</td></tr>
        <tr><td class="k">Generated</td><td>{{.GeneratedAtStr}}</td></tr>
      </table>
    </div>
  </div>

  <div class="card">
    <table class="stats" role="presentation">
      <tr>
        <td><div class="n">{{.Report.LogSummary.TotalLines}}</div><div class="l">Lines analyzed</div></td>
        <td><div class="n fatal">{{.Report.LogSummary.FatalCount}}</div><div class="l">Fatal</div></td>
        <td><div class="n err">{{.Report.LogSummary.ErrorCount}}</div><div class="l">Errors</div></td>
        <td><div class="n warn">{{.Report.LogSummary.WarnCount}}</div><div class="l">Warnings</div></td>
        <td><div class="n">{{.FindingsCount}}</div><div class="l">Findings</div></td>
      </tr>
    </table>
  </div>

  <div class="card"><div class="pad">
    <h2><span class="num">1</span>Root Cause Analysis (RCA)</h2>
    <p class="rca">{{renderInline .Report.RootCauseAnalysis}}</p>
    {{if .Report.LLMSummary}}<p class="note"><strong>Model summary:</strong> {{renderInline .Report.LLMSummary}}</p>{{end}}
    {{if gt (len .Report.CausalChain) 1}}
    <p class="chain">{{range $i, $step := .Report.CausalChain}}{{if gt $i 0}}<span class="sep">&rarr;</span>{{end}}<span class="step">{{$step}}</span>{{end}}</p>
    {{end}}
  </div></div>

  <div class="card"><div class="pad">
    <h2><span class="num">2</span>Supporting Evidence</h2>
    {{if .Report.Evidence}}
      {{range .Report.Evidence}}
      <div class="item">
        <p class="head">
          <span class="badge {{levelBadge .Level}}">{{.Level}}</span>
          <span class="pill">Line {{.LineNumber}}</span> <span class="pill">{{.RuleID}}</span>
          {{if .Timestamp}}<span class="muted">{{.Timestamp}}</span>{{end}}
          <span>{{.Reason}}</span>
        </p>
        <pre>{{.Excerpt}}</pre>
      </div>
      {{end}}
    {{else}}
      <p class="muted">No error or warning lines matched a known failure signature.</p>
    {{end}}
  </div></div>

  <div class="card"><div class="pad">
    <h2><span class="num">3</span>Detected Findings</h2>
    {{range $i, $f := .Report.Findings}}
    <div class="item">
      <p class="head">
        <span class="badge {{severityBadge $f.Severity}}">{{$f.Severity}}</span>
        <span class="title">{{add1 $i}}. {{$f.Title}}</span>
        <span class="pill">{{$f.ID}}</span>
        <span class="muted">{{pct $f.Confidence}}% confidence, {{$f.MatchCount}} matches</span>
      </p>
      <div class="muted">{{renderInline $f.Summary}}</div>
    </div>
    {{end}}
  </div></div>

  <div class="card"><div class="pad">
    <h2><span class="num">4</span>Immediate Fix &amp; Remediation</h2>
    <ol class="steps">{{range .Report.ImmediateFixes}}<li>{{renderInline .}}</li>{{end}}</ol>
  </div></div>

  <div class="card"><div class="pad">
    <h2><span class="num">5</span>Verification Steps</h2>
    <ol class="steps">{{range .Report.VerificationSteps}}<li>{{renderInline .}}</li>{{end}}</ol>
  </div></div>

  <div class="card"><div class="pad">
    <h2><span class="num">6</span>Prevention for Next Time</h2>
    <ol class="steps">{{range .Report.PreventionSteps}}<li>{{renderInline .}}</li>{{end}}</ol>
  </div></div>

  {{if .Report.DeploymentHistory}}
  <div class="card"><div class="pad">
    <h2><span class="num">7</span>Recent Deployment &amp; Version Changes</h2>
    <pre>{{.Report.DeploymentHistory}}</pre>
  </div></div>
  {{end}}

  {{if .Report.PodStatus}}
  <div class="card"><div class="pad">
    <h2><span class="num">8</span>Pod &amp; Container Status</h2>
    <pre>{{.Report.PodStatus}}</pre>
  </div></div>
  {{end}}

  {{if .Report.NodeInfo}}
  <div class="card"><div class="pad">
    <h2><span class="num">9</span>Node Diagnostics</h2>
    <pre>{{.Report.NodeInfo}}</pre>
  </div></div>
  {{end}}

  {{if .Report.ToolCalls}}
  <div class="card"><div class="pad">
    <h2><span class="num">10</span>Tools Invoked</h2>
    <table class="tools">
      <thead><tr><th>Tool</th><th>Status</th><th>Lines</th><th>Note</th><th>Arguments</th></tr></thead>
      <tbody>
        {{range .Report.ToolCalls}}
        <tr>
          <td><code class="inline-cmd">{{.Tool}}</code></td>
          <td>{{.Status}}</td>
          <td>{{.LinesRead}}</td>
          <td>{{.Note}}</td>
          <td><code class="inline-cmd">{{.Arguments}}</code></td>
        </tr>
        {{end}}
      </tbody>
    </table>
  </div></div>
  {{end}}

  <p class="foot">Generated {{.GeneratedAtStr}} by k8s-incidents-agent</p>
</div>
</body>
</html>
`
