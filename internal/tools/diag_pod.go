package tools

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type keyRefDoc struct {
	Name     string `json:"name"`
	Key      string `json:"key"`
	Optional bool   `json:"optional"`
}

type probeDoc struct {
	InitialDelaySeconds int `json:"initialDelaySeconds"`
	PeriodSeconds       int `json:"periodSeconds"`
	TimeoutSeconds      int `json:"timeoutSeconds"`
	FailureThreshold    int `json:"failureThreshold"`
	HTTPGet             *struct {
		Path string `json:"path"`
		Port any    `json:"port"`
	} `json:"httpGet"`
	TCPSocket *struct {
		Port any `json:"port"`
	} `json:"tcpSocket"`
	Exec *struct {
		Command []string `json:"command"`
	} `json:"exec"`
}

type ctrDoc struct {
	Name      string `json:"name"`
	Image     string `json:"image"`
	Resources struct {
		Requests map[string]string `json:"requests"`
		Limits   map[string]string `json:"limits"`
	} `json:"resources"`
	Env []struct {
		Name      string `json:"name"`
		Value     string `json:"value"`
		ValueFrom *struct {
			ConfigMapKeyRef *keyRefDoc `json:"configMapKeyRef"`
			SecretKeyRef    *keyRefDoc `json:"secretKeyRef"`
		} `json:"valueFrom"`
	} `json:"env"`
	EnvFrom []struct {
		ConfigMapRef *keyRefDoc `json:"configMapRef"`
		SecretRef    *keyRefDoc `json:"secretRef"`
	} `json:"envFrom"`
	LivenessProbe   *probeDoc      `json:"livenessProbe"`
	ReadinessProbe  *probeDoc      `json:"readinessProbe"`
	StartupProbe    *probeDoc      `json:"startupProbe"`
	SecurityContext map[string]any `json:"securityContext"`
}

type volDoc struct {
	Name                  string `json:"name"`
	PersistentVolumeClaim *struct {
		ClaimName string `json:"claimName"`
	} `json:"persistentVolumeClaim"`
	ConfigMap *struct {
		Name     string `json:"name"`
		Optional bool   `json:"optional"`
	} `json:"configMap"`
	Secret *struct {
		SecretName string `json:"secretName"`
		Optional   bool   `json:"optional"`
	} `json:"secret"`
	EmptyDir map[string]any `json:"emptyDir"`
}

type podDoc struct {
	Metadata struct {
		Name      string            `json:"name"`
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		NodeName       string   `json:"nodeName"`
		Containers     []ctrDoc `json:"containers"`
		InitContainers []ctrDoc `json:"initContainers"`
		Volumes        []volDoc `json:"volumes"`
	} `json:"spec"`
}

func (p podDoc) allContainers() []ctrDoc {
	return append(append([]ctrDoc{}, p.Spec.InitContainers...), p.Spec.Containers...)
}

func getPod(ctx context.Context, run CommandRunner, pod, ns string) (podDoc, error) {
	var p podDoc
	nsa, err := nsArgs(ns)
	if err != nil {
		return p, err
	}
	pod, err = requireName("pod", pod)
	if err != nil {
		return p, err
	}
	return p, kubeJSON(ctx, run, &p, append([]string{"get", "pod", pod}, nsa...)...)
}

// parseQty converts a Kubernetes memory quantity (Ki/Mi/Gi/K/M/G or bytes) to bytes.
func parseQty(q string) (float64, bool) {
	q = strings.TrimSpace(q)
	units := []struct {
		suf string
		mul float64
	}{{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40}, {"K", 1e3}, {"M", 1e6}, {"G", 1e9}}
	for _, u := range units {
		if strings.HasSuffix(q, u.suf) {
			v, err := strconv.ParseFloat(strings.TrimSuffix(q, u.suf), 64)
			return v * u.mul, err == nil
		}
	}
	v, err := strconv.ParseFloat(q, 64)
	return v, err == nil
}

// ---------------------------------------------------------------- get_pod_resources

type PodResourcesInput struct {
	Pod       string `json:"pod" jsonschema:"Pod name"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace"`
}

// NewGetPodResourcesTool reports live CPU/memory usage next to each container's requests and limits.
func NewGetPodResourcesTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_pod_resources",
		"Shows live CPU/memory usage (kubectl top, needs metrics-server) next to each container's requests and limits, with memory usage as a percent of limit.",
		true, objParams([]string{"pod"}, map[string]ParameterSchema{"pod": sp("Pod name."), "namespace": sp("Namespace.")}),
		func(ctx context.Context, in PodResourcesInput) (string, error) {
			p, err := getPod(ctx, run, in.Pod, in.Namespace)
			if err != nil {
				return "", err
			}
			nsa, _ := nsArgs(in.Namespace)
			usage := map[string][2]string{} // container -> cpu, mem
			topOut, topErr := kube(ctx, run, append([]string{"top", "pod", p.Metadata.Name, "--containers", "--no-headers"}, nsa...)...)
			if topErr == nil {
				for _, line := range strings.Split(topOut, "\n") {
					if f := strings.Fields(line); len(f) >= 4 {
						usage[f[1]] = [2]string{f[2], f[3]}
					}
				}
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Pod: %s/%s\n=== Resources ===\n", p.Metadata.Namespace, p.Metadata.Name)
			for _, c := range p.allContainers() {
				u, has := usage[c.Name]
				line := fmt.Sprintf("container=%s cpu_request=%s cpu_limit=%s mem_request=%s mem_limit=%s",
					c.Name, dash(c.Resources.Requests["cpu"]), dash(c.Resources.Limits["cpu"]), dash(c.Resources.Requests["memory"]), dash(c.Resources.Limits["memory"]))
				if has {
					line += fmt.Sprintf(" cpu_usage=%s mem_usage=%s", u[0], u[1])
					if used, ok1 := parseQty(u[1]); ok1 {
						if lim, ok2 := parseQty(c.Resources.Limits["memory"]); ok2 && lim > 0 {
							line += fmt.Sprintf(" mem_pct_of_limit=%.0f%%", used/lim*100)
						}
					}
				}
				if c.Resources.Limits["memory"] == "" {
					line += " WARN=no_memory_limit"
				}
				b.WriteString(line + "\n")
			}
			if topErr != nil {
				fmt.Fprintf(&b, "note: live usage unavailable (%v)\n", topErr)
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- get_service_endpoints

type ServiceEndpointsInput struct {
	Service   string `json:"service,omitempty" jsonschema:"Service name (optional if pod is given)"`
	Pod       string `json:"pod,omitempty" jsonschema:"Pod name: lists the Services that select this pod"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace"`
}

type svcDoc struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Type     string            `json:"type"`
		Selector map[string]string `json:"selector"`
		Ports    []struct {
			Port       int `json:"port"`
			TargetPort any `json:"targetPort"`
		} `json:"ports"`
	} `json:"spec"`
}

type endpointsDoc struct {
	Subsets []struct {
		Addresses []struct {
			IP string `json:"ip"`
		} `json:"addresses"`
		NotReadyAddresses []struct {
			IP string `json:"ip"`
		} `json:"notReadyAddresses"`
	} `json:"subsets"`
}

// NewGetServiceEndpointsTool reports whether Services have ready backends.
func NewGetServiceEndpointsTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_service_endpoints",
		"Shows a Service's selector, ports, and ready/not-ready endpoints, or the Services that select a pod. Finds 'service has no ready backends' problems.",
		true, objParams(nil, map[string]ParameterSchema{"service": sp("Service name."), "pod": sp("Pod name."), "namespace": sp("Namespace.")}),
		func(ctx context.Context, in ServiceEndpointsInput) (string, error) {
			nsa, err := nsArgs(in.Namespace)
			if err != nil {
				return "", err
			}
			var svcs []svcDoc
			switch {
			case strings.TrimSpace(in.Service) != "":
				name, err := requireName("service", in.Service)
				if err != nil {
					return "", err
				}
				var s svcDoc
				if err := kubeJSON(ctx, run, &s, append([]string{"get", "svc", name}, nsa...)...); err != nil {
					return "", err
				}
				svcs = []svcDoc{s}
			case strings.TrimSpace(in.Pod) != "":
				p, err := getPod(ctx, run, in.Pod, in.Namespace)
				if err != nil {
					return "", err
				}
				var list struct {
					Items []svcDoc `json:"items"`
				}
				if err := kubeJSON(ctx, run, &list, append([]string{"get", "svc"}, nsa...)...); err != nil {
					return "", err
				}
				for _, s := range list.Items {
					if labelsMatch(s.Spec.Selector, p.Metadata.Labels) {
						svcs = append(svcs, s)
					}
				}
				if len(svcs) == 0 {
					return fmt.Sprintf("WARN no Service selects pod %s (labels: %s)\n", p.Metadata.Name, fmtMap(p.Metadata.Labels)), nil
				}
			default:
				return "", fmt.Errorf("service or pod is required")
			}

			var b strings.Builder
			for _, s := range svcs {
				fmt.Fprintf(&b, "Service: %s type=%s selector=%s\n", s.Metadata.Name, s.Spec.Type, fmtMap(s.Spec.Selector))
				for _, pt := range s.Spec.Ports {
					fmt.Fprintf(&b, "  port=%d targetPort=%v\n", pt.Port, pt.TargetPort)
				}
				var ep endpointsDoc
				if err := kubeJSON(ctx, run, &ep, append([]string{"get", "endpoints", s.Metadata.Name}, nsa...)...); err != nil {
					fmt.Fprintf(&b, "  endpoints: unavailable (%v)\n", err)
					continue
				}
				ready, notReady := 0, 0
				for _, ss := range ep.Subsets {
					ready += len(ss.Addresses)
					notReady += len(ss.NotReadyAddresses)
				}
				fmt.Fprintf(&b, "  endpoints ready=%d not_ready=%d\n", ready, notReady)
				if ready == 0 {
					fmt.Fprintf(&b, "  WARN Service %s has no ready endpoints\n", s.Metadata.Name)
				}
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- get_pvc_info

type PVCInfoInput struct {
	PVC       string `json:"pvc,omitempty" jsonschema:"PersistentVolumeClaim name (optional if pod is given)"`
	Pod       string `json:"pod,omitempty" jsonschema:"Pod name: inspects every PVC the pod mounts"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace"`
}

// NewGetPVCInfoTool reports PVC/PV binding state and related events.
func NewGetPVCInfoTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_pvc_info",
		"Shows PVC phase, StorageClass, bound PV and capacity, plus PVC events (provisioning/attach/mount failures). Accepts a PVC name or a pod.",
		true, objParams(nil, map[string]ParameterSchema{"pvc": sp("PVC name."), "pod": sp("Pod name."), "namespace": sp("Namespace.")}),
		func(ctx context.Context, in PVCInfoInput) (string, error) {
			nsa, err := nsArgs(in.Namespace)
			if err != nil {
				return "", err
			}
			var claims []string
			if c := strings.TrimSpace(in.PVC); c != "" {
				if _, err := requireName("pvc", c); err != nil {
					return "", err
				}
				claims = []string{c}
			} else if strings.TrimSpace(in.Pod) != "" {
				p, err := getPod(ctx, run, in.Pod, in.Namespace)
				if err != nil {
					return "", err
				}
				for _, v := range p.Spec.Volumes {
					if v.PersistentVolumeClaim != nil {
						claims = append(claims, v.PersistentVolumeClaim.ClaimName)
					}
				}
				if len(claims) == 0 {
					return "pod mounts no PersistentVolumeClaims\n", nil
				}
			} else {
				return "", fmt.Errorf("pvc or pod is required")
			}

			var b strings.Builder
			for _, c := range claims {
				var pvc struct {
					Spec struct {
						StorageClassName string   `json:"storageClassName"`
						VolumeName       string   `json:"volumeName"`
						AccessModes      []string `json:"accessModes"`
					} `json:"spec"`
					Status struct {
						Phase    string            `json:"phase"`
						Capacity map[string]string `json:"capacity"`
					} `json:"status"`
				}
				if err := kubeJSON(ctx, run, &pvc, append([]string{"get", "pvc", c}, nsa...)...); err != nil {
					fmt.Fprintf(&b, "pvc=%s ERROR %v\n", c, err)
					continue
				}
				fmt.Fprintf(&b, "pvc=%s phase=%s storageClass=%s volume=%s capacity=%s access=%s\n",
					c, pvc.Status.Phase, dash(pvc.Spec.StorageClassName), dash(pvc.Spec.VolumeName), dash(pvc.Status.Capacity["storage"]), strings.Join(pvc.Spec.AccessModes, ","))
				if pvc.Status.Phase != "Bound" {
					fmt.Fprintf(&b, "  WARN pvc %s is %s (not Bound)\n", c, pvc.Status.Phase)
				}
				if ev, err := kube(ctx, run, append([]string{"get", "events", "--field-selector=involvedObject.name=" + c, "--sort-by=.lastTimestamp"}, nsa...)...); err == nil && strings.TrimSpace(ev) != "" {
					b.WriteString("  events:\n")
					for _, l := range strings.Split(strings.TrimSpace(ev), "\n") {
						b.WriteString("    " + l + "\n")
					}
				}
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- get_config_refs

type ConfigRefsInput struct {
	Pod       string `json:"pod" jsonschema:"Pod name"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Kubernetes namespace"`
}

type cfgRef struct {
	kind, name, key, use string
	optional             bool
}

// NewGetConfigRefsTool checks that ConfigMaps/Secrets a pod references exist and contain the keys it needs.
// Secret values are never read into the output: only key names are inspected.
func NewGetConfigRefsTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_config_refs",
		"Lists ConfigMaps and Secrets a pod references (env, envFrom, volumes) and verifies each exists and has the referenced keys. Never prints values.",
		true, objParams([]string{"pod"}, map[string]ParameterSchema{"pod": sp("Pod name."), "namespace": sp("Namespace.")}),
		func(ctx context.Context, in ConfigRefsInput) (string, error) {
			p, err := getPod(ctx, run, in.Pod, in.Namespace)
			if err != nil {
				return "", err
			}
			nsa, _ := nsArgs(in.Namespace)
			var refs []cfgRef
			for _, c := range p.allContainers() {
				for _, e := range c.Env {
					if e.ValueFrom == nil {
						continue
					}
					if r := e.ValueFrom.ConfigMapKeyRef; r != nil {
						refs = append(refs, cfgRef{"configmap", r.Name, r.Key, "env:" + c.Name, r.Optional})
					}
					if r := e.ValueFrom.SecretKeyRef; r != nil {
						refs = append(refs, cfgRef{"secret", r.Name, r.Key, "env:" + c.Name, r.Optional})
					}
				}
				for _, ef := range c.EnvFrom {
					if ef.ConfigMapRef != nil {
						refs = append(refs, cfgRef{"configmap", ef.ConfigMapRef.Name, "", "envFrom:" + c.Name, ef.ConfigMapRef.Optional})
					}
					if ef.SecretRef != nil {
						refs = append(refs, cfgRef{"secret", ef.SecretRef.Name, "", "envFrom:" + c.Name, ef.SecretRef.Optional})
					}
				}
			}
			for _, v := range p.Spec.Volumes {
				if v.ConfigMap != nil {
					refs = append(refs, cfgRef{"configmap", v.ConfigMap.Name, "", "volume:" + v.Name, v.ConfigMap.Optional})
				}
				if v.Secret != nil {
					refs = append(refs, cfgRef{"secret", v.Secret.SecretName, "", "volume:" + v.Name, v.Secret.Optional})
				}
			}
			if len(refs) == 0 {
				return "pod references no ConfigMaps or Secrets\n", nil
			}

			keysOf := map[string]map[string]bool{} // "kind/name" -> keys, nil = missing
			errOf := map[string]error{}
			for _, r := range refs {
				id := r.kind + "/" + r.name
				if _, done := keysOf[id]; done {
					continue
				}
				if err := validName("name", r.name); err != nil {
					keysOf[id], errOf[id] = nil, err
					continue
				}
				var doc struct {
					Data       map[string]any `json:"data"`
					BinaryData map[string]any `json:"binaryData"`
				}
				if err := kubeJSON(ctx, run, &doc, append([]string{"get", r.kind, r.name}, nsa...)...); err != nil {
					keysOf[id], errOf[id] = nil, err
					continue
				}
				keys := map[string]bool{}
				for k := range doc.Data {
					keys[k] = true
				}
				for k := range doc.BinaryData {
					keys[k] = true
				}
				keysOf[id] = keys
			}

			var b strings.Builder
			fmt.Fprintf(&b, "Pod: %s/%s\n", p.Metadata.Namespace, p.Metadata.Name)
			seen := map[string]bool{}
			for _, r := range refs {
				id := r.kind + "/" + r.name
				line := fmt.Sprintf("%s used_by=%s key=%s optional=%t", id, r.use, dash(r.key), r.optional)
				keys := keysOf[id]
				switch {
				case keys == nil:
					sev := "ERROR"
					if r.optional {
						sev = "INFO"
					}
					line = sev + " MISSING " + line
				case r.key != "" && !keys[r.key]:
					line = "ERROR MISSING_KEY " + line
				default:
					line = "ok " + line
				}
				if !seen[line] {
					seen[line] = true
					b.WriteString(line + "\n")
				}
			}
			var ids []string
			for id, keys := range keysOf {
				if keys != nil {
					ks := make([]string, 0, len(keys))
					for k := range keys {
						ks = append(ks, k)
					}
					sort.Strings(ks)
					ids = append(ids, fmt.Sprintf("%s keys=[%s]", id, strings.Join(ks, ",")))
				}
			}
			sort.Strings(ids)
			if len(ids) > 0 {
				b.WriteString("=== Available keys ===\n" + strings.Join(ids, "\n") + "\n")
			}
			return b.String(), nil
		})
}
