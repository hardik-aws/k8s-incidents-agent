package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ParameterSchema describes JSON Schema properties for an agent tool.
type ParameterSchema struct {
	Type        string                     `json:"type"`
	Description string                     `json:"description,omitempty"`
	Properties  map[string]ParameterSchema `json:"properties,omitempty"`
	Required    []string                   `json:"required,omitempty"`
}

// Tool defines an executable capability that the investigation agent can invoke.
type Tool interface {
	Name() string
	Description() string
	Parameters() ParameterSchema
	Execute(ctx context.Context, rawArgs json.RawMessage) (string, error)
}

// Registry stores tools available to the investigation agent by name.
type Registry struct {
	tools map[string]Tool
	order []string
}

// NewRegistry creates a Registry populated with the given tools.
func NewRegistry(tools ...Tool) *Registry {
	r := &Registry{
		tools: make(map[string]Tool, len(tools)),
	}
	for _, t := range tools {
		r.Register(t)
	}
	return r
}

// Register adds or replaces a tool in the registry.
func (r *Registry) Register(t Tool) {
	if _, exists := r.tools[t.Name()]; !exists {
		r.order = append(r.order, t.Name())
	}
	r.tools[t.Name()] = t
}

// Get retrieves a tool by name.
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// List returns all registered tools in registration order.
func (r *Registry) List() []Tool {
	out := make([]Tool, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name])
	}
	return out
}

// Execute invokes a named tool with JSON-encoded arguments.
func (r *Registry) Execute(ctx context.Context, name string, rawArgs json.RawMessage) (string, error) {
	t, ok := r.Get(name)
	if !ok {
		return "", fmt.Errorf("unknown tool %q", name)
	}
	return t.Execute(ctx, rawArgs)
}

// SanitizeModelArgs hardens tool arguments that came from an LLM: it drops cluster-selection
// keys (kubeconfig, context) and rejects names that kubectl would parse as flags.
func SanitizeModelArgs(raw json.RawMessage) (json.RawMessage, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("decode tool args: %w", err)
	}
	delete(m, "kubeconfig")
	delete(m, "context")
	for _, k := range []string{"pod", "namespace", "container", "deployment", "node", "since"} {
		if s, ok := m[k].(string); ok && strings.HasPrefix(strings.TrimSpace(s), "-") {
			return nil, fmt.Errorf("invalid %s %q: must not start with '-'", k, s)
		}
	}
	return json.Marshal(m)
}
