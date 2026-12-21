package app

import (
	"context"
	"strings"
	"testing"
)

func TestNewLLMProviders(t *testing.T) {
	ctx := context.Background()
	t.Setenv("MODEL_PROVIDER", "nope")
	if _, err := newLLM(ctx); err == nil || !strings.Contains(err.Error(), "unsupported MODEL_PROVIDER") {
		t.Fatalf("want unsupported error, got %v", err)
	}
	t.Setenv("MODEL_PROVIDER", "bedrock")
	t.Setenv("BEDROCK_MODEL_ID", "")
	if _, err := newLLM(ctx); err == nil || !strings.Contains(err.Error(), "BEDROCK_MODEL_ID") {
		t.Fatalf("want missing model id error, got %v", err)
	}
	t.Setenv("BEDROCK_MODEL_ID", "us.anthropic.claude-sonnet-5-5-v1:0")
	t.Setenv("BEDROCK_REGION", "us-east-1")
	m, err := newLLM(ctx)
	if err != nil || m.Name() != "us.anthropic.claude-sonnet-5-5-v1:0" {
		t.Fatalf("bedrock model: %v %v", m, err)
	}
}
