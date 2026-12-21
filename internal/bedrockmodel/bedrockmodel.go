// Package bedrockmodel implements the ADK model.LLM interface on top of the Amazon Bedrock
// Converse API, so the agent can use any Bedrock model that supports tool use (Claude, Nova,
// Llama and others) with the IAM role of the task, pod or runtime. No API key is involved.
//
// Streaming is not used: a streaming request is answered with one complete response.
package bedrockmodel

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// converser is the part of the Bedrock runtime client this package uses (a fake in tests).
type converser interface {
	Converse(ctx context.Context, in *bedrockruntime.ConverseInput, optFns ...func(*bedrockruntime.Options)) (*bedrockruntime.ConverseOutput, error)
}

// Model is a Bedrock-backed model.LLM.
type Model struct {
	id     string
	client converser
}

// NewModel returns a model for the given Bedrock model ID or inference profile ID/ARN.
// An empty region uses the default AWS configuration (AWS_REGION, profile, IMDS and so on).
func NewModel(ctx context.Context, modelID, region string) (*Model, error) {
	if strings.TrimSpace(modelID) == "" {
		return nil, fmt.Errorf("bedrock model id is required (set BEDROCK_MODEL_ID)")
	}
	var opts []func(*config.LoadOptions) error
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	if cfg.Region == "" {
		return nil, fmt.Errorf("no AWS region: set AWS_REGION or BEDROCK_REGION")
	}
	return &Model{id: modelID, client: bedrockruntime.NewFromConfig(cfg)}, nil
}

func (m *Model) Name() string                     { return m.id }
func (m *Model) Capabilities() model.Capabilities { return model.Capabilities{} }

// GenerateContent sends one Converse call and yields the complete answer.
func (m *Model) GenerateContent(ctx context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		in, err := buildInput(m.id, req)
		if err != nil {
			yield(nil, err)
			return
		}
		out, err := m.client.Converse(ctx, in)
		if err != nil {
			yield(nil, fmt.Errorf("bedrock converse: %w", err))
			return
		}
		resp, err := toResponse(out)
		yield(resp, err)
	}
}

func buildInput(modelID string, req *model.LLMRequest) (*bedrockruntime.ConverseInput, error) {
	in := &bedrockruntime.ConverseInput{ModelId: aws.String(modelID)}
	cfg := req.Config
	if cfg != nil {
		if cfg.SystemInstruction != nil {
			if t := joinText(cfg.SystemInstruction); t != "" {
				in.System = []types.SystemContentBlock{&types.SystemContentBlockMemberText{Value: t}}
			}
		}
		ic := &types.InferenceConfiguration{StopSequences: cfg.StopSequences}
		if cfg.MaxOutputTokens > 0 {
			ic.MaxTokens = aws.Int32(cfg.MaxOutputTokens)
		}
		ic.Temperature, ic.TopP = cfg.Temperature, cfg.TopP
		in.InferenceConfig = ic
		tc, err := toolConfig(cfg.Tools)
		if err != nil {
			return nil, err
		}
		in.ToolConfig = tc
	}
	msgs, err := toMessages(req.Contents)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("bedrock: request has no messages")
	}
	in.Messages = msgs
	return in, nil
}

func joinText(c *genai.Content) string {
	var parts []string
	for _, p := range c.Parts {
		if p != nil && p.Text != "" && !p.Thought {
			parts = append(parts, p.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// toMessages converts genai contents to Converse messages. Converse needs alternating roles,
// so neighbours with the same role are merged, and tool results are matched to tool calls by id.
func toMessages(contents []*genai.Content) ([]types.Message, error) {
	var msgs []types.Message
	pending := map[string][]string{} // function name -> call ids not yet answered
	n := 0
	add := func(role types.ConversationRole, b types.ContentBlock) {
		if len(msgs) > 0 && msgs[len(msgs)-1].Role == role {
			msgs[len(msgs)-1].Content = append(msgs[len(msgs)-1].Content, b)
			return
		}
		msgs = append(msgs, types.Message{Role: role, Content: []types.ContentBlock{b}})
	}
	for _, c := range contents {
		if c == nil {
			continue
		}
		role := types.ConversationRoleUser
		if c.Role == "model" {
			role = types.ConversationRoleAssistant
		}
		for _, p := range c.Parts {
			switch {
			case p == nil || p.Thought:
			case p.FunctionCall != nil:
				id := p.FunctionCall.ID
				if id == "" {
					n++
					id = fmt.Sprintf("call_%d", n)
				}
				pending[p.FunctionCall.Name] = append(pending[p.FunctionCall.Name], id)
				args := p.FunctionCall.Args
				if args == nil {
					args = map[string]any{}
				}
				add(types.ConversationRoleAssistant, &types.ContentBlockMemberToolUse{Value: types.ToolUseBlock{
					ToolUseId: aws.String(id), Name: aws.String(p.FunctionCall.Name), Input: document.NewLazyDocument(args)}})
			case p.FunctionResponse != nil:
				id := p.FunctionResponse.ID
				if q := pending[p.FunctionResponse.Name]; id == "" && len(q) > 0 {
					id, pending[p.FunctionResponse.Name] = q[0], q[1:]
				}
				if id == "" {
					return nil, fmt.Errorf("bedrock: tool result for %q has no matching tool call", p.FunctionResponse.Name)
				}
				resp := p.FunctionResponse.Response
				if resp == nil {
					resp = map[string]any{}
				}
				add(types.ConversationRoleUser, &types.ContentBlockMemberToolResult{Value: types.ToolResultBlock{
					ToolUseId: aws.String(id),
					Content:   []types.ToolResultContentBlock{&types.ToolResultContentBlockMemberJson{Value: document.NewLazyDocument(resp)}}}})
			case p.Text != "":
				add(role, &types.ContentBlockMemberText{Value: p.Text})
			}
		}
	}
	return msgs, nil
}

func toolConfig(tools []*genai.Tool) (*types.ToolConfiguration, error) {
	var out []types.Tool
	for _, t := range tools {
		if t == nil {
			continue
		}
		for _, fd := range t.FunctionDeclarations {
			var schema any = map[string]any{"type": "object", "properties": map[string]any{}}
			switch {
			case fd.ParametersJsonSchema != nil:
				schema = fd.ParametersJsonSchema
			case fd.Parameters != nil:
				schema = schemaToJSON(fd.Parameters)
			}
			out = append(out, &types.ToolMemberToolSpec{Value: types.ToolSpecification{
				Name:        aws.String(fd.Name),
				Description: aws.String(fd.Description),
				InputSchema: &types.ToolInputSchemaMemberJson{Value: document.NewLazyDocument(schema)},
			}})
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return &types.ToolConfiguration{Tools: out}, nil
}

// schemaToJSON converts a genai.Schema (upper-case types) to a JSON Schema map.
func schemaToJSON(s *genai.Schema) map[string]any {
	m := map[string]any{}
	if s.Type != "" {
		m["type"] = strings.ToLower(string(s.Type))
	}
	if s.Description != "" {
		m["description"] = s.Description
	}
	if len(s.Enum) > 0 {
		m["enum"] = s.Enum
	}
	if len(s.Required) > 0 {
		m["required"] = s.Required
	}
	if s.Items != nil {
		m["items"] = schemaToJSON(s.Items)
	}
	if len(s.Properties) > 0 {
		props := map[string]any{}
		for k, v := range s.Properties {
			props[k] = schemaToJSON(v)
		}
		m["properties"] = props
	}
	if m["type"] == "object" && m["properties"] == nil {
		m["properties"] = map[string]any{}
	}
	return m
}

func toResponse(out *bedrockruntime.ConverseOutput) (*model.LLMResponse, error) {
	msg, ok := out.Output.(*types.ConverseOutputMemberMessage)
	if !ok {
		return nil, fmt.Errorf("bedrock: unexpected output type %T", out.Output)
	}
	content := &genai.Content{Role: "model"}
	for _, b := range msg.Value.Content {
		switch v := b.(type) {
		case *types.ContentBlockMemberText:
			if v.Value != "" {
				content.Parts = append(content.Parts, genai.NewPartFromText(v.Value))
			}
		case *types.ContentBlockMemberToolUse:
			args := map[string]any{}
			if v.Value.Input != nil {
				raw, err := v.Value.Input.MarshalSmithyDocument()
				if err == nil {
					_ = json.Unmarshal(raw, &args)
				}
			}
			content.Parts = append(content.Parts, &genai.Part{FunctionCall: &genai.FunctionCall{
				ID: aws.ToString(v.Value.ToolUseId), Name: aws.ToString(v.Value.Name), Args: args}})
		}
	}
	resp := &model.LLMResponse{Content: content, TurnComplete: true, FinishReason: finishReason(out.StopReason)}
	if u := out.Usage; u != nil {
		resp.UsageMetadata = &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount: aws.ToInt32(u.InputTokens), CandidatesTokenCount: aws.ToInt32(u.OutputTokens), TotalTokenCount: aws.ToInt32(u.TotalTokens)}
	}
	return resp, nil
}

func finishReason(r types.StopReason) genai.FinishReason {
	switch r {
	case types.StopReasonMaxTokens:
		return genai.FinishReasonMaxTokens
	case types.StopReasonContentFiltered, types.StopReasonGuardrailIntervened:
		return genai.FinishReasonSafety
	default:
		return genai.FinishReasonStop
	}
}
