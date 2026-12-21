package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/hardikshah/k8s-incidents-agent/internal/investigator"
	"github.com/hardikshah/k8s-incidents-agent/internal/model"
	"github.com/hardikshah/k8s-incidents-agent/internal/tools"
)

// Provider identifies an optional LLM backend for report enrichment.
type Provider string

const (
	ProviderNone   Provider = "none"
	ProviderAuto   Provider = "auto"
	ProviderGemini Provider = "gemini"
	ProviderOpenAI Provider = "openai"
)

// Client enriches deterministic investigation findings using an LLM API over standard net/http.
type Client struct {
	provider   Provider
	apiKey     string
	modelName  string
	baseURL    string
	httpClient *http.Client
}

// NewClient creates an optional LLM enricher from provider selection and environment variables.
// Returns nil when no provider is enabled or no API key is configured.
func NewClient(provider Provider, modelOverride string) (*Client, error) {
	switch provider {
	case "", ProviderNone:
		return nil, nil
	case ProviderAuto:
		if key := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")); key != "" {
			return newGeminiClient(key, modelOverride), nil
		}
		if key := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); key != "" {
			return newOpenAIClient(key, modelOverride), nil
		}
		return nil, nil
	case ProviderGemini:
		key := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
		if key == "" {
			return nil, fmt.Errorf("GEMINI_API_KEY is required when provider=gemini")
		}
		return newGeminiClient(key, modelOverride), nil
	case ProviderOpenAI:
		key := strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
		if key == "" {
			return nil, fmt.Errorf("OPENAI_API_KEY is required when provider=openai")
		}
		return newOpenAIClient(key, modelOverride), nil
	default:
		return nil, fmt.Errorf("unsupported llm provider %q (use auto, none, gemini, or openai)", provider)
	}
}

func newGeminiClient(apiKey, modelOverride string) *Client {
	m := strings.TrimSpace(modelOverride)
	if m == "" {
		m = "gemini-3.5-flash-lite"
	}
	return &Client{
		provider:   ProviderGemini,
		apiKey:     apiKey,
		modelName:  m,
		baseURL:    "https://generativelanguage.googleapis.com/v1beta",
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func newOpenAIClient(apiKey, modelOverride string) *Client {
	m := strings.TrimSpace(modelOverride)
	if m == "" {
		m = "gpt-4o-mini"
	}
	return &Client{
		provider:   ProviderOpenAI,
		apiKey:     apiKey,
		modelName:  m,
		baseURL:    "https://api.openai.com/v1",
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) Name() string {
	return string(c.provider) + ":" + c.modelName
}

// Enrich sends condensed investigation evidence to the configured LLM and parses structured RCA/fix/prevention JSON.
func (c *Client) Enrich(ctx context.Context, report model.InvestigationReport, errorExcerpts []string) (*investigator.EnrichmentResult, error) {
	return c.EnrichWithTools(ctx, report, errorExcerpts, nil)
}

// EnrichWithTools enriches the report and allows the LLM to invoke registered tools (such as get_pod_logs).
func (c *Client) EnrichWithTools(ctx context.Context, report model.InvestigationReport, errorExcerpts []string, registry *tools.Registry) (*investigator.EnrichmentResult, error) {
	if registry != nil {
		registry = registry.ReadOnly() // model-driven loops never see mutating tools
	}
	prompt := buildPrompt(report, errorExcerpts, registry)

	var rawText string
	var err error
	switch c.provider {
	case ProviderGemini:
		rawText, err = c.callGemini(ctx, prompt, registry)
	case ProviderOpenAI:
		rawText, err = c.callOpenAI(ctx, prompt, registry)
	default:
		return nil, fmt.Errorf("unsupported provider %q", c.provider)
	}
	if err != nil {
		return nil, err
	}

	return parseEnrichmentJSON(rawText)
}

func buildPrompt(report model.InvestigationReport, errorExcerpts []string, registry *tools.Registry) string {
	var b strings.Builder
	b.WriteString("You are a senior Kubernetes SRE investigating an incident from logs.\n")
	if registry != nil && len(registry.List()) > 0 {
		b.WriteString("You have access to tools and other read-only diagnostics (see tool list) if you need additional logs, events, status, rollouts, config, network, storage or node diagnostics.\n")
	}
	b.WriteString("When finished, return ONLY a valid JSON object with keys:\n")
	b.WriteString(`{"summary":"...","root_cause_analysis":"...","immediate_fixes":["..."],"prevention_steps":["..."]}` + "\n\n")
	b.WriteString(fmt.Sprintf("Target: namespace=%q pod=%q container=%q deployment=%q node=%q\n", report.Target.Namespace, report.Target.Pod, report.Target.Container, report.Target.Deployment, report.Target.Node))
	b.WriteString(fmt.Sprintf("Detected primary incident: %s (severity=%s)\n", report.IncidentTitle, report.Severity))
	b.WriteString("Heuristic RCA: " + report.RootCauseAnalysis + "\n")
	if report.DeploymentHistory != "" {
		b.WriteString("\nRecent deployment & version history:\n" + report.DeploymentHistory + "\n")
	}
	if report.PodStatus != "" {
		b.WriteString("\nPod & container status:\n" + report.PodStatus + "\n")
	}
	if report.NodeInfo != "" {
		b.WriteString("\nNode diagnostics:\n" + report.NodeInfo + "\n")
	}
	if len(errorExcerpts) > 0 {
		b.WriteString("\nKey error excerpts:\n")
		for _, line := range errorExcerpts {
			b.WriteString("- " + line + "\n")
		}
	}
	return b.String()
}

func (c *Client) callGemini(ctx context.Context, prompt string, registry *tools.Registry) (string, error) {
	url := fmt.Sprintf("%s/models/%s:generateContent", c.baseURL, c.modelName)
	headers := map[string]string{"x-goog-api-key": c.apiKey}
	contents := []map[string]any{
		{"role": "user", "parts": []map[string]any{{"text": prompt}}},
	}

	var toolDecls []map[string]any
	if registry != nil {
		for _, t := range registry.List() {
			toolDecls = append(toolDecls, map[string]any{
				"name":        t.Name(),
				"description": t.Description(),
				"parameters":  t.Parameters(),
			})
		}
	}

	const maxTurns = 4
	for turn := 0; turn < maxTurns; turn++ {
		body := map[string]any{"contents": contents}
		if len(toolDecls) > 0 {
			// Gemini rejects a JSON response type together with function calling; parseEnrichmentJSON copes with plain text.
			body["tools"] = []map[string]any{{"functionDeclarations": toolDecls}}
		} else {
			body["generationConfig"] = map[string]any{"responseMimeType": "application/json"}
		}

		respBytes, err := c.postJSON(ctx, url, body, headers)
		if err != nil {
			return "", err
		}

		var parsed struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text         string `json:"text"`
						FunctionCall *struct {
							Name string          `json:"name"`
							Args json.RawMessage `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			return "", fmt.Errorf("decode gemini response: %w", err)
		}
		if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
			return "", fmt.Errorf("gemini returned empty candidates")
		}

		var modelParts []map[string]any
		var funcResponses []map[string]any
		var textOut strings.Builder

		for _, part := range parsed.Candidates[0].Content.Parts {
			if part.FunctionCall != nil && registry != nil {
				modelParts = append(modelParts, map[string]any{
					"functionCall": map[string]any{
						"name": part.FunctionCall.Name,
						"args": json.RawMessage(part.FunctionCall.Args),
					},
				})
				out, execErr := executeModelTool(ctx, registry, part.FunctionCall.Name, part.FunctionCall.Args)
				respObj := map[string]any{"output": truncateToolOutput(out, 12000)}
				if execErr != nil {
					respObj = map[string]any{"error": execErr.Error()}
				}
				funcResponses = append(funcResponses, map[string]any{
					"functionResponse": map[string]any{
						"name":     part.FunctionCall.Name,
						"response": respObj,
					},
				})
			} else if part.Text != "" {
				textOut.WriteString(part.Text)
			}
		}

		if len(funcResponses) == 0 {
			return textOut.String(), nil
		}
		contents = append(contents,
			map[string]any{"role": "model", "parts": modelParts},
			map[string]any{"role": "user", "parts": funcResponses},
		)
	}

	return "", fmt.Errorf("gemini exceeded max tool-calling turns")
}

func (c *Client) callOpenAI(ctx context.Context, prompt string, registry *tools.Registry) (string, error) {
	url := c.baseURL + "/chat/completions"
	messages := []map[string]any{
		{"role": "system", "content": "You are a Kubernetes SRE. Output strictly valid JSON."},
		{"role": "user", "content": prompt},
	}

	var openAITools []map[string]any
	if registry != nil {
		for _, t := range registry.List() {
			openAITools = append(openAITools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name(),
					"description": t.Description(),
					"parameters":  t.Parameters(),
				},
			})
		}
	}

	headers := map[string]string{
		"Authorization": "Bearer " + c.apiKey,
	}

	const maxTurns = 4
	for turn := 0; turn < maxTurns; turn++ {
		body := map[string]any{
			"model":           c.modelName,
			"messages":        messages,
			"response_format": map[string]string{"type": "json_object"},
		}
		if len(openAITools) > 0 {
			body["tools"] = openAITools
		}

		respBytes, err := c.postJSON(ctx, url, body, headers)
		if err != nil {
			return "", err
		}

		var parsed struct {
			Choices []struct {
				Message struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			return "", fmt.Errorf("decode openai response: %w", err)
		}
		if len(parsed.Choices) == 0 {
			return "", fmt.Errorf("openai returned empty choices")
		}

		msg := parsed.Choices[0].Message
		if len(msg.ToolCalls) == 0 || registry == nil {
			return msg.Content, nil
		}

		messages = append(messages, map[string]any{
			"role":       "assistant",
			"content":    msg.Content,
			"tool_calls": msg.ToolCalls,
		})
		for _, tc := range msg.ToolCalls {
			out, execErr := executeModelTool(ctx, registry, tc.Function.Name, json.RawMessage(tc.Function.Arguments))
			toolResult := truncateToolOutput(out, 12000)
			if execErr != nil {
				toolResult = "error: " + execErr.Error()
			}
			messages = append(messages, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"content":      toolResult,
			})
		}
	}

	return "", fmt.Errorf("openai exceeded max tool-calling turns")
}

func executeModelTool(ctx context.Context, registry *tools.Registry, name string, args json.RawMessage) (string, error) {
	clean, err := tools.SanitizeModelArgs(args)
	if err != nil {
		return "", err
	}
	return registry.Execute(ctx, name, clean)
}

func truncateToolOutput(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return model.CutUTF8(s, maxLen) + "\n...[truncated]..."
}

func (c *Client) postJSON(ctx context.Context, endpoint string, payload any, headers map[string]string) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err // drop the request URL from the message
		}
		return nil, fmt.Errorf("llm request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("llm API returned %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return respBody, nil
}

func parseEnrichmentJSON(raw string) (*investigator.EnrichmentResult, error) {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)

	var out struct {
		Summary           string   `json:"summary"`
		RootCauseAnalysis string   `json:"root_cause_analysis"`
		ImmediateFixes    []string `json:"immediate_fixes"`
		PreventionSteps   []string `json:"prevention_steps"`
	}
	if err := json.Unmarshal([]byte(cleaned), &out); err != nil {
		return nil, fmt.Errorf("parse llm json: %w", err)
	}
	return &investigator.EnrichmentResult{
		Summary:           out.Summary,
		RootCauseAnalysis: out.RootCauseAnalysis,
		ImmediateFixes:    out.ImmediateFixes,
		PreventionSteps:   out.PreventionSteps,
	}, nil
}
