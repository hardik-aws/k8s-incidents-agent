package tools

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// Read-only tools for custom resources (CRDs) and the owner chain above a workload.
// They print metadata and status only, never spec, so secrets embedded in a CR are not exposed.

var kindRe = regexp.MustCompile(`^[A-Za-z0-9]([-A-Za-z0-9.]{0,251}[A-Za-z0-9])?$`)

// resourceRef validates a kubectl resource type such as "certificates.cert-manager.io" or "Rollout.argoproj.io".
func resourceRef(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", fmt.Errorf("kind is required")
	}
	if !kindRe.MatchString(v) {
		return "", fmt.Errorf("invalid kind %q: use <plural>.<group>, for example certificates.cert-manager.io", v)
	}
	if strings.HasPrefix(strings.ToLower(v), "secret") {
		return "", fmt.Errorf("secrets are not readable with this tool")
	}
	return v, nil
}

type crCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type crObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name              string   `json:"name"`
		Namespace         string   `json:"namespace"`
		Generation        int64    `json:"generation"`
		DeletionTimestamp string   `json:"deletionTimestamp"`
		Finalizers        []string `json:"finalizers"`
		OwnerReferences   []struct {
			APIVersion string `json:"apiVersion"`
			Kind       string `json:"kind"`
			Name       string `json:"name"`
			Controller *bool  `json:"controller"`
		} `json:"ownerReferences"`
	} `json:"metadata"`
	Status struct {
		ObservedGeneration int64         `json:"observedGeneration"`
		Phase              string        `json:"phase"`
		State              string        `json:"state"`
		Conditions         []crCondition `json:"conditions"`
	} `json:"status"`
}

var (
	goodConds = map[string]bool{"Ready": true, "Available": true, "Synced": true, "Healthy": true, "Reconciled": true, "Established": true, "Succeeded": true, "Complete": true}
	badConds  = map[string]bool{"Failed": true, "Degraded": true, "Stalled": true, "Error": true, "Failure": true}
)

// problems lists why a custom resource looks unhealthy. Empty means nothing suspicious.
func (o crObject) problems() []string {
	var out []string
	if o.Metadata.DeletionTimestamp != "" {
		out = append(out, fmt.Sprintf("stuck deleting since %s (finalizers: %s)", o.Metadata.DeletionTimestamp, dash(strings.Join(o.Metadata.Finalizers, ","))))
	}
	if og := o.Status.ObservedGeneration; og > 0 && og < o.Metadata.Generation {
		out = append(out, fmt.Sprintf("controller behind: generation=%d observedGeneration=%d", o.Metadata.Generation, og))
	}
	for _, c := range o.Status.Conditions {
		if (goodConds[c.Type] && c.Status == "False") || (badConds[c.Type] && c.Status == "True") {
			out = append(out, fmt.Sprintf("%s=%s reason=%s message=%s", c.Type, c.Status, dash(c.Reason), truncateField(c.Message, 200)))
		}
	}
	return out
}

func truncateField(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func (o crObject) summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s/%s apiVersion=%s generation=%d observedGeneration=%d phase=%s state=%s\n",
		o.Kind, dash(o.Metadata.Namespace), o.Metadata.Name, o.APIVersion, o.Metadata.Generation, o.Status.ObservedGeneration, dash(o.Status.Phase), dash(o.Status.State))
	if o.Metadata.DeletionTimestamp != "" {
		fmt.Fprintf(&b, "deletionTimestamp=%s finalizers=%s\n", o.Metadata.DeletionTimestamp, dash(strings.Join(o.Metadata.Finalizers, ",")))
	} else if len(o.Metadata.Finalizers) > 0 {
		fmt.Fprintf(&b, "finalizers=%s\n", strings.Join(o.Metadata.Finalizers, ","))
	}
	for _, r := range o.Metadata.OwnerReferences {
		fmt.Fprintf(&b, "owner=%s/%s (%s) controller=%t\n", r.Kind, r.Name, r.APIVersion, r.Controller != nil && *r.Controller)
	}
	for _, c := range o.Status.Conditions {
		fmt.Fprintf(&b, "condition %s=%s reason=%s message=%s\n", c.Type, c.Status, dash(c.Reason), truncateField(c.Message, 300))
	}
	return b.String()
}

type crdList struct {
	Items []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Spec struct {
			Group string `json:"group"`
			Scope string `json:"scope"`
			Names struct {
				Kind   string `json:"kind"`
				Plural string `json:"plural"`
			} `json:"names"`
			Versions []struct {
				Name   string `json:"name"`
				Served bool   `json:"served"`
			} `json:"versions"`
		} `json:"spec"`
		Status struct {
			Conditions []crCondition `json:"conditions"`
		} `json:"status"`
	} `json:"items"`
}

// ---------------------------------------------------------------- list_crds

type ListCRDsInput struct {
	Group    string `json:"group,omitempty" jsonschema:"Only CRDs in this API group, for example cert-manager.io"`
	Contains string `json:"contains,omitempty" jsonschema:"Only CRDs whose name contains this text"`
}

// NewListCRDsTool lists CustomResourceDefinitions so the model knows which custom kinds exist.
func NewListCRDsTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("list_crds",
		"Lists CustomResourceDefinitions in the cluster (kind, API group, scope, served versions) and flags CRDs that are not Established. Use to discover custom kinds before inspecting them.",
		true, objParams(nil, map[string]ParameterSchema{"group": sp("Filter by API group."), "contains": sp("Filter by name substring.")}),
		func(ctx context.Context, in ListCRDsInput) (string, error) {
			var l crdList
			if err := kubeJSON(ctx, run, &l, "get", "crd"); err != nil {
				return "", err
			}
			group, contains := strings.ToLower(strings.TrimSpace(in.Group)), strings.ToLower(strings.TrimSpace(in.Contains))
			var b strings.Builder
			n := 0
			for _, c := range l.Items {
				if (group != "" && strings.ToLower(c.Spec.Group) != group) || (contains != "" && !strings.Contains(strings.ToLower(c.Metadata.Name), contains)) {
					continue
				}
				if n == 100 {
					b.WriteString("... truncated at 100 CRDs, narrow with group or contains\n")
					break
				}
				n++
				var vers []string
				for _, v := range c.Spec.Versions {
					if v.Served {
						vers = append(vers, v.Name)
					}
				}
				warn := ""
				for _, cd := range c.Status.Conditions {
					if (cd.Type == "Established" || cd.Type == "NamesAccepted") && cd.Status != "True" {
						warn += fmt.Sprintf(" WARN %s=%s", cd.Type, cd.Status)
					}
				}
				fmt.Fprintf(&b, "%s kind=%s scope=%s versions=%s%s\n", c.Metadata.Name, c.Spec.Names.Kind, c.Spec.Scope, strings.Join(vers, ","), warn)
			}
			if n == 0 {
				return "no matching CRDs (total in cluster: " + fmt.Sprint(len(l.Items)) + ")\n", nil
			}
			return fmt.Sprintf("CRDs shown: %d of %d\n%s", n, len(l.Items), b.String()), nil
		})
}

// ---------------------------------------------------------------- get_custom_resource

type CustomResourceInput struct {
	Kind      string `json:"kind" jsonschema:"Resource type as plural.group, for example certificates.cert-manager.io"`
	Name      string `json:"name,omitempty" jsonschema:"Object name. Empty lists objects with their health"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Namespace. Empty for cluster-scoped kinds"`
}

// NewGetCustomResourceTool shows status, conditions, finalizers, owners and events of a custom resource.
func NewGetCustomResourceTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_custom_resource",
		"Inspects a custom resource: generation vs observedGeneration, conditions with reasons, finalizers (stuck deletion), owners and recent events. Spec is never printed. With no name it lists objects and flags unhealthy ones.",
		true, objParams([]string{"kind"}, map[string]ParameterSchema{
			"kind":      sp("plural.group, for example certificates.cert-manager.io."),
			"name":      sp("Object name. Omit to list."),
			"namespace": sp("Namespace. Omit for cluster-scoped kinds."),
		}),
		func(ctx context.Context, in CustomResourceInput) (string, error) {
			kind, err := resourceRef(in.Kind)
			if err != nil {
				return "", err
			}
			name, err := optName("name", in.Name)
			if err != nil {
				return "", err
			}
			nsA, err := nsArgs(in.Namespace)
			if err != nil {
				return "", err
			}
			if name == "" {
				var l struct {
					Items []crObject `json:"items"`
				}
				if err := kubeJSON(ctx, run, &l, append([]string{"get", kind}, nsA...)...); err != nil {
					return "", err
				}
				var b strings.Builder
				fmt.Fprintf(&b, "%s objects=%d\n", kind, len(l.Items))
				for i, o := range l.Items {
					if i == 50 {
						b.WriteString("... truncated at 50 objects\n")
						break
					}
					if p := o.problems(); len(p) > 0 {
						fmt.Fprintf(&b, "UNHEALTHY %s/%s: %s\n", dash(o.Metadata.Namespace), o.Metadata.Name, strings.Join(p, "; "))
					} else {
						fmt.Fprintf(&b, "ok %s/%s\n", dash(o.Metadata.Namespace), o.Metadata.Name)
					}
				}
				return b.String(), nil
			}
			var o crObject
			if err := kubeJSON(ctx, run, &o, append([]string{"get", kind, name}, nsA...)...); err != nil {
				return "", err
			}
			var b strings.Builder
			b.WriteString(o.summary())
			if p := o.problems(); len(p) > 0 {
				b.WriteString("PROBLEMS:\n- " + strings.Join(p, "\n- ") + "\n")
			}
			evArgs := append([]string{"get", "events", "--field-selector=involvedObject.name=" + name, "--sort-by=.lastTimestamp"}, nsA...)
			if ev, err := kube(ctx, run, evArgs...); err == nil && strings.TrimSpace(ev) != "" {
				lines := strings.Split(strings.TrimSpace(ev), "\n")
				if len(lines) > 15 {
					lines = append(lines[:1], lines[len(lines)-14:]...)
				}
				b.WriteString("=== Events ===\n" + strings.Join(lines, "\n") + "\n")
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- find_unhealthy_custom_resources

type UnhealthyCRInput struct {
	Namespace string `json:"namespace" jsonschema:"Namespace to scan"`
}

const maxCRDScan = 40

// NewFindUnhealthyCustomResourcesTool scans every namespaced CRD in a namespace for unhealthy objects.
func NewFindUnhealthyCustomResourcesTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("find_unhealthy_custom_resources",
		"Scans all namespaced custom resource kinds in a namespace and lists objects that are not Ready/Available, stuck deleting, behind on generation, or report Failed/Degraded. Use when a pod is managed by an operator or when many CRDs exist.",
		true, objParams([]string{"namespace"}, map[string]ParameterSchema{"namespace": sp("Namespace to scan.")}),
		func(ctx context.Context, in UnhealthyCRInput) (string, error) {
			ns, err := requireName("namespace", in.Namespace)
			if err != nil {
				return "", err
			}
			var crds crdList
			if err := kubeJSON(ctx, run, &crds, "get", "crd"); err != nil {
				return "", err
			}
			var b strings.Builder
			scanned, skipped, found := 0, 0, 0
			for _, c := range crds.Items {
				if c.Spec.Scope != "Namespaced" {
					continue
				}
				if scanned >= maxCRDScan {
					skipped++
					continue
				}
				scanned++
				ref := c.Spec.Names.Plural + "." + c.Spec.Group
				var l struct {
					Items []crObject `json:"items"`
				}
				if err := kubeJSON(ctx, run, &l, "get", ref, "-n", ns); err != nil {
					skipped++
					continue
				}
				for _, o := range l.Items {
					if p := o.problems(); len(p) > 0 {
						found++
						fmt.Fprintf(&b, "%s %s: %s\n", ref, o.Metadata.Name, strings.Join(p, "; "))
					}
				}
			}
			head := fmt.Sprintf("Namespace %s: scanned %d CRD kinds, unhealthy objects=%d, skipped (forbidden/error/over cap %d)=%d\n", ns, scanned, found, maxCRDScan, skipped)
			if found == 0 {
				return head + "none\n", nil
			}
			return head + b.String(), nil
		})
}

// ---------------------------------------------------------------- get_owner_chain

type OwnerChainInput struct {
	Kind      string `json:"kind" jsonschema:"Start resource type, for example pod or deployments.apps"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

const maxOwnerHops = 6

// NewGetOwnerChainTool follows ownerReferences from an object up to the top-level controller (often a custom resource).
func NewGetOwnerChainTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_owner_chain",
		"Follows ownerReferences upward from an object (for example Pod to ReplicaSet to Deployment to a custom resource such as a Rollout or an operator-managed CR) and prints the health of the top owner. Use to find which operator or CR manages a failing pod.",
		true, objParams([]string{"kind", "name"}, map[string]ParameterSchema{
			"kind": sp("Start type, for example pod."), "name": sp("Object name."), "namespace": sp("Namespace."),
		}),
		func(ctx context.Context, in OwnerChainInput) (string, error) {
			kind, err := resourceRef(in.Kind)
			if err != nil {
				return "", err
			}
			name, err := requireName("name", in.Name)
			if err != nil {
				return "", err
			}
			nsA, err := nsArgs(in.Namespace)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			var last crObject
			for hop := 0; hop <= maxOwnerHops; hop++ {
				var o crObject
				if err := kubeJSON(ctx, run, &o, append([]string{"get", kind, name}, nsA...)...); err != nil {
					if hop == 0 {
						return "", err
					}
					fmt.Fprintf(&b, "(could not read owner %s/%s: %v)\n", kind, name, err)
					break
				}
				last = o
				fmt.Fprintf(&b, "%s%s %s\n", strings.Repeat("  ", hop), o.Kind, o.Metadata.Name)
				if len(o.Metadata.OwnerReferences) == 0 {
					break
				}
				ref := o.Metadata.OwnerReferences[0]
				for _, r := range o.Metadata.OwnerReferences {
					if r.Controller != nil && *r.Controller {
						ref = r
					}
				}
				group := ""
				if i := strings.Index(ref.APIVersion, "/"); i >= 0 {
					group = ref.APIVersion[:i]
				}
				kind = ref.Kind
				if group != "" {
					kind += "." + group
				}
				if kind, err = resourceRef(kind); err != nil {
					break
				}
				if name, err = requireName("name", ref.Name); err != nil {
					break
				}
			}
			b.WriteString("=== Top owner ===\n" + last.summary())
			if p := last.problems(); len(p) > 0 {
				b.WriteString("PROBLEMS:\n- " + strings.Join(p, "\n- ") + "\n")
			}
			return b.String(), nil
		})
}
