package bedrockmodel

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type fake struct {
	got *bedrockruntime.ConverseInput
	out *bedrockruntime.ConverseOutput
}

func (f *fake) Converse(_ context.Context, in *bedrockruntime.ConverseInput, _ ...func(*bedrockruntime.Options)) (*bedrockruntime.ConverseOutput, error) {
	f.got = in
	return f.out, nil
}

func run(t *testing.T, f *fake, req *model.LLMRequest) *model.LLMResponse {
	t.Helper()
	m := &Model{id: "test-model", client: f}
	for resp, err := range m.GenerateContent(context.Background(), req, true) {
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	t.Fatal("no response")
	return nil
}

func TestRequestMapping(t *testing.T) {
	f := &fake{out: &bedrockruntime.ConverseOutput{
		StopReason: types.StopReasonToolUse,
		Usage:      &types.TokenUsage{InputTokens: aws.Int32(10), OutputTokens: aws.Int32(5), TotalTokens: aws.Int32(15)},
		Output: &types.ConverseOutputMemberMessage{Value: types.Message{Role: types.ConversationRoleAssistant, Content: []types.ContentBlock{
			&types.ContentBlockMemberText{Value: "checking"},
			&types.ContentBlockMemberToolUse{Value: types.ToolUseBlock{ToolUseId: aws.String("t1"), Name: aws.String("get_pod_logs"),
				Input: document.NewLazyDocument(map[string]any{"pod": "web-1"})}},
		}}},
	}}
	req := &model.LLMRequest{
		Contents: []*genai.Content{
			{Role: "user", Parts: []*genai.Part{genai.NewPartFromText("why crash?")}},
			{Role: "model", Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "get_pod_logs", Args: map[string]any{"pod": "web-1"}}}}},
			{Role: "user", Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{Name: "get_pod_logs", Response: map[string]any{"output": "OOMKilled"}}}}},
		},
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText("be brief", "user"),
			MaxOutputTokens:   256,
			Tools: []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{{
				Name: "get_pod_logs", Description: "logs",
				Parameters: &genai.Schema{Type: genai.TypeObject, Required: []string{"pod"}, Properties: map[string]*genai.Schema{"pod": {Type: genai.TypeString}}},
			}}}},
		},
	}
	resp := run(t, f, req)

	in := f.got
	if len(in.Messages) != 3 || in.Messages[0].Role != types.ConversationRoleUser || in.Messages[1].Role != types.ConversationRoleAssistant || in.Messages[2].Role != types.ConversationRoleUser {
		t.Fatalf("roles wrong: %+v", in.Messages)
	}
	use := in.Messages[1].Content[0].(*types.ContentBlockMemberToolUse).Value
	res := in.Messages[2].Content[0].(*types.ContentBlockMemberToolResult).Value
	if aws.ToString(use.ToolUseId) == "" || aws.ToString(use.ToolUseId) != aws.ToString(res.ToolUseId) {
		t.Fatalf("tool result id %q does not match tool call id %q", aws.ToString(res.ToolUseId), aws.ToString(use.ToolUseId))
	}
	if aws.ToInt32(in.InferenceConfig.MaxTokens) != 256 || len(in.System) != 1 {
		t.Fatalf("config not mapped: %+v", in)
	}
	spec := in.ToolConfig.Tools[0].(*types.ToolMemberToolSpec).Value
	raw, _ := spec.InputSchema.(*types.ToolInputSchemaMemberJson).Value.MarshalSmithyDocument()
	var schema map[string]any
	_ = json.Unmarshal(raw, &schema)
	if schema["type"] != "object" || schema["properties"].(map[string]any)["pod"].(map[string]any)["type"] != "string" {
		t.Fatalf("schema types must be lower-case JSON Schema: %s", raw)
	}

	calls := resp.Content.Parts[1].FunctionCall
	if resp.Content.Parts[0].Text != "checking" || calls.Name != "get_pod_logs" || calls.Args["pod"] != "web-1" || calls.ID != "t1" {
		t.Fatalf("response not mapped: %+v", resp.Content.Parts)
	}
	if resp.UsageMetadata.TotalTokenCount != 15 {
		t.Fatalf("usage not mapped: %+v", resp.UsageMetadata)
	}
}

func TestSameRoleNeighboursAreMerged(t *testing.T) {
	msgs, err := toMessages([]*genai.Content{
		{Role: "user", Parts: []*genai.Part{genai.NewPartFromText("a")}},
		{Role: "user", Parts: []*genai.Part{genai.NewPartFromText("b")}},
	})
	if err != nil || len(msgs) != 1 || len(msgs[0].Content) != 2 {
		t.Fatalf("msgs=%+v err=%v", msgs, err)
	}
}

func TestToolResultWithoutCallIsRejected(t *testing.T) {
	_, err := toMessages([]*genai.Content{{Role: "user", Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{Name: "x"}}}}})
	if err == nil {
		t.Fatal("want error")
	}
}
