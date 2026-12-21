// Package agentcore adapts the ADK HTTP API to the Bedrock AgentCore Runtime contract
// (GET /ping, POST /invocations).
package agentcore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// AgentCore Runtime talks to a container with GET /ping and POST /invocations (default port 8080).
// This adapter serves that contract and forwards each call to the ADK API server running in the
// same process on loopback, so the agent code itself does not change.

const (
	agentcoreSessionHeader = "X-Amzn-Bedrock-AgentCore-Runtime-Session-Id"
	agentcoreUser          = "agentcore"
	maxPromptBytes         = 64 << 10
)

type invocationRequest struct {
	Prompt    string `json:"prompt"`
	SessionID string `json:"session_id"`
}

type adkEvent struct {
	Author  string `json:"author"`
	Partial bool   `json:"partial"`
	Content *struct {
		Role  string `json:"role"`
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
	} `json:"content"`
	ErrorMessage   string          `json:"errorMessage"`
	RequestedInput json.RawMessage `json:"requestedInput"`
}

func newAgentcoreHandler(adkBase, app string, client *http.Client) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"Healthy"}`))
	})
	mux.HandleFunc("POST /invocations", func(w http.ResponseWriter, r *http.Request) {
		var in invocationRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPromptBytes))
		if err := dec.Decode(&in); err != nil || strings.TrimSpace(in.Prompt) == "" {
			http.Error(w, `{"error":"body must be JSON with a non-empty \"prompt\""}`, http.StatusBadRequest)
			return
		}
		sid := r.Header.Get(agentcoreSessionHeader)
		if sid == "" {
			sid = in.SessionID
		}
		if sid == "" {
			sid = fmt.Sprintf("s-%d", time.Now().UnixNano())
		}
		text, err := runTurn(r.Context(), client, adkBase, app, sid, in.Prompt)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			log.Printf("agentcore: invocation failed: %v", err)
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "agent run failed"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"response": text, "session_id": sid})
	})
	return mux
}

// runTurn makes sure the session exists, runs one user turn and returns the final model text.
func runTurn(ctx context.Context, c *http.Client, base, app, sid, prompt string) (string, error) {
	sessionURL := fmt.Sprintf("%s/apps/%s/users/%s/sessions/%s", base, app, agentcoreUser, sid)
	if code, err := adkDo(ctx, c, http.MethodGet, sessionURL, nil, nil); err != nil {
		return "", err
	} else if code == http.StatusNotFound {
		if code, err = adkDo(ctx, c, http.MethodPost, sessionURL, []byte(`{}`), nil); err != nil || code >= 300 {
			return "", fmt.Errorf("create session: status %d: %v", code, err)
		}
	}
	body, _ := json.Marshal(map[string]any{
		"appName": app, "userId": agentcoreUser, "sessionId": sid,
		"newMessage": map[string]any{"role": "user", "parts": []map[string]string{{"text": prompt}}},
	})
	var events []adkEvent
	if code, err := adkDo(ctx, c, http.MethodPost, base+"/run", body, &events); err != nil || code >= 300 {
		return "", fmt.Errorf("run: status %d: %v", code, err)
	}
	return finalText(events)
}

// finalText returns the last non-partial model text. A turn that stops to wait for human
// confirmation (write tools) cannot be answered over this one-shot API, so it is an error.
func finalText(events []adkEvent) (string, error) {
	text := ""
	for _, e := range events {
		if len(e.RequestedInput) > 0 && string(e.RequestedInput) != "null" {
			return "", fmt.Errorf("agent asked for confirmation; write tools are not supported over /invocations")
		}
		if e.ErrorMessage != "" {
			return "", fmt.Errorf("agent error: %s", e.ErrorMessage)
		}
		if e.Partial || e.Content == nil || e.Content.Role != "model" {
			continue
		}
		var sb strings.Builder
		for _, p := range e.Content.Parts {
			sb.WriteString(p.Text)
		}
		if sb.Len() > 0 {
			text = sb.String()
		}
	}
	return text, nil
}

func adkDo(ctx context.Context, c *http.Client, method, url string, body []byte, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		return resp.StatusCode, fmt.Errorf("%s", bytes.TrimSpace(data[:min(len(data), 500)]))
	}
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

// Serve starts the contract server on :8080 (override with AGENTCORE_PORT).
func Serve(adkBase, app string) error {
	port := os.Getenv("AGENTCORE_PORT")
	if port == "" {
		port = "8080"
	}
	srv := &http.Server{
		Addr:              "0.0.0.0:" + port,
		Handler:           newAgentcoreHandler(adkBase, app, &http.Client{Timeout: 10 * time.Minute}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return srv.ListenAndServe()
}
