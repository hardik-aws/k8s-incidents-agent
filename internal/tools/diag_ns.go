package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// ---------------------------------------------------------------- get_namespace_overview

type NamespaceOverviewInput struct {
	Namespace string `json:"namespace" jsonschema:"Kubernetes namespace"`
}

// NewGetNamespaceOverviewTool summarizes unhealthy pods, warning events, and quota usage for a namespace.
func NewGetNamespaceOverviewTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_namespace_overview",
		"Summarizes a namespace: non-Running or not-ready pods with restart counts, recent Warning events, and ResourceQuota usage. Use when no single pod is named.",
		true, objParams([]string{"namespace"}, map[string]ParameterSchema{"namespace": sp("Namespace.")}),
		func(ctx context.Context, in NamespaceOverviewInput) (string, error) {
			ns, err := requireName("namespace", in.Namespace)
			if err != nil {
				return "", err
			}
			var pods struct {
				Items []struct {
					Metadata struct {
						Name string `json:"name"`
					} `json:"metadata"`
					Status struct {
						Phase             string `json:"phase"`
						ContainerStatuses []struct {
							Ready        bool `json:"ready"`
							RestartCount int  `json:"restartCount"`
							State        struct {
								Waiting *struct {
									Reason string `json:"reason"`
								} `json:"waiting"`
							} `json:"state"`
						} `json:"containerStatuses"`
					} `json:"status"`
				} `json:"items"`
			}
			if err := kubeJSON(ctx, run, &pods, "get", "pods", "-n", ns); err != nil {
				return "", err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Namespace: %s pods=%d\n=== Unhealthy Pods ===\n", ns, len(pods.Items))
			unhealthy := 0
			for _, p := range pods.Items {
				restarts, notReady, reason := 0, 0, ""
				for _, c := range p.Status.ContainerStatuses {
					restarts += c.RestartCount
					if !c.Ready {
						notReady++
					}
					if c.State.Waiting != nil && reason == "" {
						reason = c.State.Waiting.Reason
					}
				}
				if p.Status.Phase == "Succeeded" || (p.Status.Phase == "Running" && notReady == 0 && restarts < 3) {
					continue
				}
				unhealthy++
				fmt.Fprintf(&b, "pod=%s phase=%s not_ready_containers=%d restarts=%d waiting_reason=%s\n", p.Metadata.Name, p.Status.Phase, notReady, restarts, dash(reason))
			}
			if unhealthy == 0 {
				b.WriteString("none\n")
			}

			b.WriteString("=== Recent Warning Events ===\n")
			if ev, err := kube(ctx, run, "get", "events", "-n", ns, "--field-selector=type=Warning", "--sort-by=.lastTimestamp"); err == nil {
				lines := strings.Split(strings.TrimSpace(ev), "\n")
				if len(lines) > 25 {
					lines = append(lines[:1], lines[len(lines)-24:]...)
				}
				b.WriteString(strings.Join(lines, "\n") + "\n")
			} else {
				fmt.Fprintf(&b, "unavailable: %v\n", err)
			}

			b.WriteString("=== ResourceQuota ===\n")
			var quotas struct {
				Items []struct {
					Metadata struct {
						Name string `json:"name"`
					} `json:"metadata"`
					Status struct {
						Hard map[string]string `json:"hard"`
						Used map[string]string `json:"used"`
					} `json:"status"`
				} `json:"items"`
			}
			if err := kubeJSON(ctx, run, &quotas, "get", "resourcequota", "-n", ns); err == nil && len(quotas.Items) > 0 {
				for _, q := range quotas.Items {
					keys := make([]string, 0, len(q.Status.Hard))
					for k := range q.Status.Hard {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					for _, k := range keys {
						line := fmt.Sprintf("quota=%s resource=%s used=%s hard=%s", q.Metadata.Name, k, dash(q.Status.Used[k]), q.Status.Hard[k])
						if u, ok1 := parseQty(q.Status.Used[k]); ok1 {
							if h, ok2 := parseQty(q.Status.Hard[k]); ok2 && h > 0 && u >= h {
								line = "WARN quota exhausted " + line
							}
						}
						b.WriteString(line + "\n")
					}
				}
			} else {
				b.WriteString("none\n")
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- get_workload_spec

type WorkloadSpecInput struct {
	Pod       string `json:"pod" jsonschema:"Pod name"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace"`
}

func probeSummary(name string, p *probeDoc) string {
	if p == nil {
		return name + "=none"
	}
	kind := "other"
	switch {
	case p.HTTPGet != nil:
		kind = fmt.Sprintf("http:%s:%v", p.HTTPGet.Path, p.HTTPGet.Port)
	case p.TCPSocket != nil:
		kind = fmt.Sprintf("tcp:%v", p.TCPSocket.Port)
	case p.Exec != nil:
		kind = "exec"
	}
	return fmt.Sprintf("%s=%s(delay=%ds period=%ds timeout=%ds failures=%d)", name, kind, p.InitialDelaySeconds, p.PeriodSeconds, p.TimeoutSeconds, p.FailureThreshold)
}

// NewGetWorkloadSpecTool shows the parts of a pod spec that explain restarts and failures. Env values are never printed.
func NewGetWorkloadSpecTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_workload_spec",
		"Shows a pod's image, resources, probes (with timings), env var NAMES only (no values), security context and volumes. Use to judge probe timing and missing limits.",
		true, objParams([]string{"pod"}, map[string]ParameterSchema{"pod": sp("Pod name."), "namespace": sp("Namespace.")}),
		func(ctx context.Context, in WorkloadSpecInput) (string, error) {
			p, err := getPod(ctx, run, in.Pod, in.Namespace)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Pod: %s/%s node=%s\n", p.Metadata.Namespace, p.Metadata.Name, dash(p.Spec.NodeName))
			for _, c := range p.allContainers() {
				names := make([]string, 0, len(c.Env))
				for _, e := range c.Env {
					names = append(names, e.Name)
				}
				fmt.Fprintf(&b, "container=%s image=%s\n  %s %s %s\n  env_names=[%s] requests=%s limits=%s\n",
					c.Name, c.Image,
					probeSummary("liveness", c.LivenessProbe), probeSummary("readiness", c.ReadinessProbe), probeSummary("startup", c.StartupProbe),
					strings.Join(names, ","), fmtMap(c.Resources.Requests), fmtMap(c.Resources.Limits))
				if c.LivenessProbe != nil && c.StartupProbe == nil && c.LivenessProbe.InitialDelaySeconds < 10 {
					b.WriteString("  WARN liveness probe with short initialDelay and no startupProbe: slow starts may be killed\n")
				}
				if c.Resources.Limits["memory"] == "" {
					b.WriteString("  WARN no memory limit\n")
				}
				if len(c.SecurityContext) > 0 {
					fmt.Fprintf(&b, "  securityContext=%v\n", c.SecurityContext)
				}
			}
			var vols []string
			for _, v := range p.Spec.Volumes {
				kind := "other"
				switch {
				case v.PersistentVolumeClaim != nil:
					kind = "pvc:" + v.PersistentVolumeClaim.ClaimName
				case v.ConfigMap != nil:
					kind = "configmap:" + v.ConfigMap.Name
				case v.Secret != nil:
					kind = "secret:" + v.Secret.SecretName
				case v.EmptyDir != nil:
					kind = "emptyDir"
				}
				vols = append(vols, v.Name+"="+kind)
			}
			fmt.Fprintf(&b, "volumes=[%s]\n", strings.Join(vols, ","))
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- get_hpa_status

type HPAStatusInput struct {
	Target    string `json:"target,omitempty" jsonschema:"Scale target (e.g. Deployment name) to filter by"`
	Namespace string `json:"namespace" jsonschema:"Kubernetes namespace"`
}

// NewGetHPAStatusTool reports HorizontalPodAutoscaler state.
func NewGetHPAStatusTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_hpa_status",
		"Shows HorizontalPodAutoscalers: min/max/current/desired replicas, conditions (ScalingLimited, AbleToScale), and recent HPA events.",
		true, objParams([]string{"namespace"}, map[string]ParameterSchema{"target": sp("Scale target name filter."), "namespace": sp("Namespace.")}),
		func(ctx context.Context, in HPAStatusInput) (string, error) {
			ns, err := requireName("namespace", in.Namespace)
			if err != nil {
				return "", err
			}
			target, err := optName("target", in.Target)
			if err != nil {
				return "", err
			}
			var list struct {
				Items []struct {
					Metadata struct {
						Name string `json:"name"`
					} `json:"metadata"`
					Spec struct {
						Min *int `json:"minReplicas"`
						Max int  `json:"maxReplicas"`
						Ref struct {
							Kind string `json:"kind"`
							Name string `json:"name"`
						} `json:"scaleTargetRef"`
					} `json:"spec"`
					Status struct {
						Current    int `json:"currentReplicas"`
						Desired    int `json:"desiredReplicas"`
						Conditions []struct {
							Type, Status, Reason, Message string
						} `json:"conditions"`
					} `json:"status"`
				} `json:"items"`
			}
			if err := kubeJSON(ctx, run, &list, "get", "hpa", "-n", ns); err != nil {
				return "", err
			}
			var b strings.Builder
			n := 0
			for _, h := range list.Items {
				if target != "" && h.Spec.Ref.Name != target {
					continue
				}
				n++
				min := 1
				if h.Spec.Min != nil {
					min = *h.Spec.Min
				}
				fmt.Fprintf(&b, "hpa=%s target=%s/%s min=%d max=%d current=%d desired=%d\n", h.Metadata.Name, h.Spec.Ref.Kind, h.Spec.Ref.Name, min, h.Spec.Max, h.Status.Current, h.Status.Desired)
				if h.Status.Current >= h.Spec.Max {
					b.WriteString("  WARN at maxReplicas: cannot scale further\n")
				}
				for _, c := range h.Status.Conditions {
					fmt.Fprintf(&b, "  condition=%s status=%s reason=%s message=%q\n", c.Type, c.Status, dash(c.Reason), oneLine(c.Message))
				}
			}
			if n == 0 {
				return "no HorizontalPodAutoscalers found\n", nil
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- get_network_policies

type NetworkPoliciesInput struct {
	Pod       string `json:"pod" jsonschema:"Pod name"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace"`
}

// NewGetNetworkPoliciesTool lists NetworkPolicies that select a pod.
func NewGetNetworkPoliciesTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_network_policies",
		"Lists NetworkPolicies selecting a pod, their policy types, and ingress/egress rule counts. A selected pod with policyTypes Egress and no egress rules cannot reach anything.",
		true, objParams([]string{"pod"}, map[string]ParameterSchema{"pod": sp("Pod name."), "namespace": sp("Namespace.")}),
		func(ctx context.Context, in NetworkPoliciesInput) (string, error) {
			p, err := getPod(ctx, run, in.Pod, in.Namespace)
			if err != nil {
				return "", err
			}
			nsa, _ := nsArgs(in.Namespace)
			var list struct {
				Items []struct {
					Metadata struct {
						Name string `json:"name"`
					} `json:"metadata"`
					Spec struct {
						PodSelector struct {
							MatchLabels      map[string]string `json:"matchLabels"`
							MatchExpressions []any             `json:"matchExpressions"`
						} `json:"podSelector"`
						PolicyTypes []string `json:"policyTypes"`
						Ingress     []any    `json:"ingress"`
						Egress      []any    `json:"egress"`
					} `json:"spec"`
				} `json:"items"`
			}
			if err := kubeJSON(ctx, run, &list, append([]string{"get", "networkpolicy"}, nsa...)...); err != nil {
				return "", err
			}
			var b strings.Builder
			selected := 0
			for _, np := range list.Items {
				sel := np.Spec.PodSelector
				matches := len(sel.MatchLabels) == 0 && len(sel.MatchExpressions) == 0 || labelsMatch(sel.MatchLabels, p.Metadata.Labels)
				note := ""
				if len(sel.MatchExpressions) > 0 {
					note = " (matchExpressions present: verify selection manually)"
					matches = matches || len(sel.MatchLabels) == 0
				}
				if !matches {
					continue
				}
				selected++
				types := np.Spec.PolicyTypes
				fmt.Fprintf(&b, "policy=%s types=%s ingress_rules=%d egress_rules=%d%s\n", np.Metadata.Name, strings.Join(types, ","), len(np.Spec.Ingress), len(np.Spec.Egress), note)
				for _, t := range types {
					if t == "Egress" && len(np.Spec.Egress) == 0 {
						b.WriteString("  WARN default-deny egress: pod cannot open outbound connections (including DNS)\n")
					}
					if t == "Ingress" && len(np.Spec.Ingress) == 0 {
						b.WriteString("  WARN default-deny ingress: pod accepts no inbound traffic\n")
					}
				}
			}
			if selected == 0 {
				return fmt.Sprintf("no NetworkPolicy selects pod %s (all traffic allowed)\n", p.Metadata.Name), nil
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- get_ingress_status

type IngressStatusInput struct {
	Ingress   string `json:"ingress,omitempty" jsonschema:"Ingress name (optional: lists all in the namespace)"`
	Namespace string `json:"namespace" jsonschema:"Kubernetes namespace"`
}

// NewGetIngressStatusTool reports Ingress rules, backends and their endpoint health.
func NewGetIngressStatusTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_ingress_status",
		"Shows Ingress class, hosts/paths, backend Services with ready endpoint counts, load balancer address, and Ingress events. Helps with 502/503/504 problems.",
		true, objParams([]string{"namespace"}, map[string]ParameterSchema{"ingress": sp("Ingress name."), "namespace": sp("Namespace.")}),
		func(ctx context.Context, in IngressStatusInput) (string, error) {
			ns, err := requireName("namespace", in.Namespace)
			if err != nil {
				return "", err
			}
			name, err := optName("ingress", in.Ingress)
			if err != nil {
				return "", err
			}
			type ingDoc struct {
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
				Spec struct {
					Class *string `json:"ingressClassName"`
					Rules []struct {
						Host string `json:"host"`
						HTTP struct {
							Paths []struct {
								Path    string `json:"path"`
								Backend struct {
									Service struct {
										Name string `json:"name"`
										Port struct {
											Number int    `json:"number"`
											Name   string `json:"name"`
										} `json:"port"`
									} `json:"service"`
								} `json:"backend"`
							} `json:"paths"`
						} `json:"http"`
					} `json:"rules"`
				} `json:"spec"`
				Status struct {
					LoadBalancer struct {
						Ingress []struct{ IP, Hostname string } `json:"ingress"`
					} `json:"loadBalancer"`
				} `json:"status"`
			}
			var ings []ingDoc
			if name != "" {
				var one ingDoc
				if err := kubeJSON(ctx, run, &one, "get", "ingress", name, "-n", ns); err != nil {
					return "", err
				}
				ings = []ingDoc{one}
			} else {
				var list struct {
					Items []ingDoc `json:"items"`
				}
				if err := kubeJSON(ctx, run, &list, "get", "ingress", "-n", ns); err != nil {
					return "", err
				}
				ings = list.Items
			}
			if len(ings) == 0 {
				return "no Ingress found\n", nil
			}
			var b strings.Builder
			for _, ing := range ings {
				class := "-"
				if ing.Spec.Class != nil {
					class = *ing.Spec.Class
				}
				var addr string
				if lb := ing.Status.LoadBalancer.Ingress; len(lb) > 0 {
					addr = dash(lb[0].IP + lb[0].Hostname)
				} else {
					addr = "none (WARN: no load balancer address assigned)"
				}
				fmt.Fprintf(&b, "ingress=%s class=%s address=%s\n", ing.Metadata.Name, class, addr)
				for _, r := range ing.Spec.Rules {
					for _, pa := range r.HTTP.Paths {
						svc := pa.Backend.Service
						if svc.Name == "" {
							fmt.Fprintf(&b, "  host=%s path=%s -> non-Service backend (resource); not checked\n", dash(r.Host), dash(pa.Path))
							continue
						}
						ready := "unknown"
						var ep endpointsDoc
						if err := kubeJSON(ctx, run, &ep, "get", "endpoints", svc.Name, "-n", ns); err == nil {
							n := 0
							for _, ss := range ep.Subsets {
								n += len(ss.Addresses)
							}
							ready = fmt.Sprint(n)
						}
						line := fmt.Sprintf("  host=%s path=%s -> svc=%s port=%v ready_endpoints=%s", dash(r.Host), dash(pa.Path), svc.Name, portLabel(svc.Port.Number, svc.Port.Name), ready)
						if ready == "0" {
							line += " WARN backend has no ready endpoints (expect 503)"
						}
						b.WriteString(line + "\n")
					}
				}
				if ev, err := kube(ctx, run, "get", "events", "-n", ns, "--field-selector=involvedObject.name="+ing.Metadata.Name); err == nil && strings.TrimSpace(ev) != "" {
					b.WriteString("  events:\n" + ev)
				}
			}
			return b.String(), nil
		})
}

func portLabel(n int, name string) string {
	if name != "" {
		return name
	}
	return fmt.Sprint(n)
}
