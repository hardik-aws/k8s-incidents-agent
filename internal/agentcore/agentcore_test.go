package agentcore

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentcoreInvocation(t *testing.T) {
	created := false
	adk := http.NewServeMux()
	adk.HandleFunc("GET /apps/app/users/agentcore/sessions/s1", func(w http.ResponseWriter, _ *http.Request) {
		if !created {
			http.NotFound(w, nil)
		}
	})
	adk.HandleFunc("POST /apps/app/users/agentcore/sessions/s1", func(w http.ResponseWriter, _ *http.Request) { created = true })
	adk.HandleFunc("POST /run", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"author":"a","content":{"role":"model","parts":[{"text":"part"}]},"partial":true},
			{"author":"a","content":{"role":"model","parts":[{"text":"root cause: OOMKilled"}]}}]`))
	})
	backend := httptest.NewServer(adk)
	defer backend.Close()
	h := newAgentcoreHandler(backend.URL, "app", backend.Client())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/ping", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Healthy") {
		t.Fatalf("ping: %d %s", rec.Code, rec.Body)
	}

	req := httptest.NewRequest("POST", "/invocations", strings.NewReader(`{"prompt":"why is web-1 crashing"}`))
	req.Header.Set(agentcoreSessionHeader, "s1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !created || !strings.Contains(rec.Body.String(), "OOMKilled") || strings.Contains(rec.Body.String(), "part\"") {
		t.Fatalf("invoke: %d %s created=%v", rec.Code, rec.Body, created)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/invocations", strings.NewReader(`{"prompt":" "}`)))
	if rec.Code != 400 {
		t.Fatalf("empty prompt: %d", rec.Code)
	}
}

func TestFinalTextRejectsConfirmation(t *testing.T) {
	if _, err := finalText([]adkEvent{{RequestedInput: []byte(`{"x":1}`)}}); err == nil {
		t.Fatal("want error for confirmation request")
	}
}
