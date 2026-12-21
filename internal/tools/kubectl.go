package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// ReadOnlyTool is an optional Tool extension. Tools that do not implement it are treated as read-only.
type ReadOnlyTool interface {
	ReadOnly() bool
}

// IsReadOnly reports whether a tool only reads cluster state.
func IsReadOnly(t Tool) bool {
	if ro, ok := t.(ReadOnlyTool); ok {
		return ro.ReadOnly()
	}
	return true
}

// ReadOnly returns a registry containing only the read-only tools. Use it for anything model-driven.
func (r *Registry) ReadOnly() *Registry {
	out := NewRegistry()
	for _, t := range r.List() {
		if IsReadOnly(t) {
			out.Register(t)
		}
	}
	return out
}

// funcTool adapts a typed function to the Tool interface.
type funcTool struct {
	name     string
	desc     string
	params   ParameterSchema
	readOnly bool
	fn       func(context.Context, json.RawMessage) (string, error)
}

func (t *funcTool) Name() string                { return t.name }
func (t *funcTool) Description() string         { return t.desc }
func (t *funcTool) Parameters() ParameterSchema { return t.params }
func (t *funcTool) ReadOnly() bool              { return t.readOnly }
func (t *funcTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	return t.fn(ctx, raw)
}

func newTool[T any](name, desc string, readOnly bool, params ParameterSchema, fn func(context.Context, T) (string, error)) Tool {
	return &funcTool{name: name, desc: desc, params: params, readOnly: readOnly,
		fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in T
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("decode %s args: %w", name, err)
				}
			}
			return fn(ctx, in)
		}}
}

func objParams(required []string, props map[string]ParameterSchema) ParameterSchema {
	return ParameterSchema{Type: "object", Properties: props, Required: required}
}

func sp(desc string) ParameterSchema { return ParameterSchema{Type: "string", Description: desc} }
func ip(desc string) ParameterSchema { return ParameterSchema{Type: "integer", Description: desc} }
func bp(desc string) ParameterSchema { return ParameterSchema{Type: "boolean", Description: desc} }

// nameRe matches a Kubernetes object name (DNS-1123 subdomain); it also rejects flag-like values.
var nameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

func validName(field, v string) error {
	if !nameRe.MatchString(v) {
		return fmt.Errorf("invalid %s %q: must be a lowercase Kubernetes object name", field, v)
	}
	return nil
}

func requireName(field, v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	return v, validName(field, v)
}

func optName(field, v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	return v, validName(field, v)
}

func nsArgs(ns string) ([]string, error) {
	ns, err := optName("namespace", ns)
	if err != nil || ns == "" {
		return nil, err
	}
	return []string{"-n", ns}, nil
}

// kube runs kubectl via the runner and returns stdout or a formatted error.
func kube(ctx context.Context, run CommandRunner, args ...string) (string, error) {
	stdout, stderr, err := run(ctx, "kubectl", args...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("kubectl %s failed: %s", args[0], msg)
	}
	return stdout, nil
}

// kubeJSON runs kubectl ... -o json and decodes the result into v.
func kubeJSON(ctx context.Context, run CommandRunner, v any, args ...string) error {
	out, err := kube(ctx, run, append(args, "-o", "json")...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		return fmt.Errorf("decode kubectl %s json: %w", args[0], err)
	}
	return nil
}

func orRunner(r CommandRunner) CommandRunner {
	if r == nil {
		return defaultCommandRunner
	}
	return r
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// labelsMatch reports whether every selector entry is present in labels.
func labelsMatch(selector, labels map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func fmtMap(m map[string]string) string {
	if len(m) == 0 {
		return "-"
	}
	var parts []string
	for k, v := range m {
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}
