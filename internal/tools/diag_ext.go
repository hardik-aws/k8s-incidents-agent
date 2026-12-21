package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ---------------------------------------------------------------- get_recent_changes

type RecentChangesInput struct {
	Namespace    string `json:"namespace" jsonschema:"Kubernetes namespace"`
	SinceMinutes int    `json:"since_minutes,omitempty" jsonschema:"Look-back window in minutes (default 60, max 1440)"`
}

// NewGetRecentChangesTool lists workloads, ReplicaSets, Jobs and ConfigMaps created or modified recently.
func NewGetRecentChangesTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_recent_changes",
		"Lists Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs and ConfigMaps created or modified in the last N minutes, with images. Secrets are excluded. Answers 'what changed right before this broke?'.",
		true, objParams([]string{"namespace"}, map[string]ParameterSchema{"namespace": sp("Namespace."), "since_minutes": ip("Look-back window in minutes (default 60).")}),
		func(ctx context.Context, in RecentChangesInput) (string, error) {
			ns, err := requireName("namespace", in.Namespace)
			if err != nil {
				return "", err
			}
			mins := in.SinceMinutes
			if mins <= 0 {
				mins = 60
			}
			if mins > 1440 {
				mins = 1440
			}
			var list struct {
				Items []struct {
					Kind     string `json:"kind"`
					Metadata struct {
						Name              string `json:"name"`
						CreationTimestamp string `json:"creationTimestamp"`
						ManagedFields     []struct {
							Manager     string `json:"manager"`
							Subresource string `json:"subresource"`
							Time        string `json:"time"`
						} `json:"managedFields"`
					} `json:"metadata"`
					Spec struct {
						Template struct {
							Spec struct {
								Containers []struct {
									Image string `json:"image"`
								} `json:"containers"`
							} `json:"spec"`
						} `json:"template"`
					} `json:"spec"`
				} `json:"items"`
			}
			if err := kubeJSON(ctx, run, &list, "get", "deploy,statefulset,daemonset,replicaset,job,configmap", "-n", ns, "--show-managed-fields"); err != nil {
				return "", err
			}
			cutoff := time.Now().Add(-time.Duration(mins) * time.Minute)
			type change struct {
				at   time.Time
				line string
			}
			var changes []change
			for _, it := range list.Items {
				at, _ := time.Parse(time.RFC3339, it.Metadata.CreationTimestamp)
				what, who := "created", ""
				for _, mf := range it.Metadata.ManagedFields {
					if mf.Subresource == "status" || mf.Manager == "kube-controller-manager" {
						continue // controller status churn is not a human or pipeline change
					}
					if t, err := time.Parse(time.RFC3339, mf.Time); err == nil && t.After(at) {
						at, what, who = t, "modified", mf.Manager
					}
				}
				if at.Before(cutoff) {
					continue
				}
				var imgs []string
				for _, c := range it.Spec.Template.Spec.Containers {
					imgs = append(imgs, c.Image)
				}
				line := fmt.Sprintf("%s %s/%s %s", at.UTC().Format(time.RFC3339), strings.ToLower(it.Kind), it.Metadata.Name, what)
				if who != "" {
					line += " by=" + who
				}
				if len(imgs) > 0 {
					line += " images=" + strings.Join(imgs, ",")
				}
				changes = append(changes, change{at, line})
			}
			if len(changes) == 0 {
				return fmt.Sprintf("no changes in the last %d minutes\n", mins), nil
			}
			sort.Slice(changes, func(i, j int) bool { return changes[i].at.After(changes[j].at) })
			var b strings.Builder
			fmt.Fprintf(&b, "=== Changes in namespace %s, last %d minutes (newest first) ===\n", ns, mins)
			for i, c := range changes {
				if i == 40 {
					fmt.Fprintf(&b, "... %d more\n", len(changes)-40)
					break
				}
				b.WriteString(c.line + "\n")
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- query_metrics

type QueryMetricsInput struct {
	Pod       string `json:"pod" jsonschema:"Pod name"`
	Namespace string `json:"namespace" jsonschema:"Kubernetes namespace"`
	Query     string `json:"query" jsonschema:"One of: restarts, cpu_usage, cpu_throttling, memory_working_set, oom_kills"`
	Window    string `json:"window,omitempty" jsonschema:"Look-back window such as 5m, 1h (default 15m)"`
}

var windowRe = regexp.MustCompile(`^\d{1,3}[smhd]$`)

// metricQueries are the only PromQL expressions the model may run; %[1]s is namespace, %[2]s pod, %[3]s window.
var metricQueries = map[string]string{
	"restarts":           `increase(kube_pod_container_status_restarts_total{namespace="%[1]s",pod="%[2]s"}[%[3]s])`,
	"cpu_usage":          `sum by (container)(rate(container_cpu_usage_seconds_total{namespace="%[1]s",pod="%[2]s",container!=""}[%[3]s]))`,
	"cpu_throttling":     `sum by (container)(rate(container_cpu_cfs_throttled_periods_total{namespace="%[1]s",pod="%[2]s",container!=""}[%[3]s])) / sum by (container)(rate(container_cpu_cfs_periods_total{namespace="%[1]s",pod="%[2]s",container!=""}[%[3]s]))`,
	"memory_working_set": `max by (container)(max_over_time(container_memory_working_set_bytes{namespace="%[1]s",pod="%[2]s",container!=""}[%[3]s]))`,
	"oom_kills":          `kube_pod_container_status_last_terminated_reason{namespace="%[1]s",pod="%[2]s",reason="OOMKilled"}`,
}

// NewQueryMetricsTool runs a fixed catalog of PromQL queries. baseURL defaults to $PROMETHEUS_URL; the tool reports an
// error when neither is set.
func NewQueryMetricsTool(baseURL string, client *http.Client) Tool {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return newTool("query_metrics",
		"Runs a named Prometheus query for a pod (restarts, cpu_usage, cpu_throttling, memory_working_set, oom_kills). Requires PROMETHEUS_URL. Free-form PromQL is not allowed.",
		true, objParams([]string{"pod", "namespace", "query"}, map[string]ParameterSchema{
			"pod": sp("Pod name."), "namespace": sp("Namespace."),
			"query":  sp("restarts | cpu_usage | cpu_throttling | memory_working_set | oom_kills"),
			"window": sp("Look-back window such as 5m or 1h (default 15m)."),
		}),
		func(ctx context.Context, in QueryMetricsInput) (string, error) {
			base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
			if base == "" {
				base = strings.TrimRight(strings.TrimSpace(os.Getenv("PROMETHEUS_URL")), "/")
			}
			if base == "" {
				return "", fmt.Errorf("query_metrics: PROMETHEUS_URL is not configured")
			}
			pod, err := requireName("pod", in.Pod)
			if err != nil {
				return "", err
			}
			ns, err := requireName("namespace", in.Namespace)
			if err != nil {
				return "", err
			}
			tmpl, ok := metricQueries[in.Query]
			if !ok {
				return "", fmt.Errorf("unknown query %q (use restarts, cpu_usage, cpu_throttling, memory_working_set, oom_kills)", in.Query)
			}
			win := strings.TrimSpace(in.Window)
			if win == "" {
				win = "15m"
			}
			if !windowRe.MatchString(win) {
				return "", fmt.Errorf("invalid window %q", win)
			}
			q := fmt.Sprintf(tmpl, ns, pod, win)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/query?query="+url.QueryEscape(q), nil)
			if err != nil {
				return "", err
			}
			resp, err := client.Do(req)
			if err != nil {
				return "", fmt.Errorf("prometheus request failed: %w", err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			if err != nil {
				return "", err
			}
			if resp.StatusCode >= 300 {
				return "", fmt.Errorf("prometheus returned %d", resp.StatusCode)
			}
			var parsed struct {
				Status string `json:"status"`
				Data   struct {
					Result []struct {
						Metric map[string]string `json:"metric"`
						Value  [2]any            `json:"value"`
					} `json:"result"`
				} `json:"data"`
			}
			if err := json.Unmarshal(body, &parsed); err != nil || parsed.Status != "success" {
				return "", fmt.Errorf("unexpected prometheus response")
			}
			var b strings.Builder
			fmt.Fprintf(&b, "query=%s pod=%s/%s window=%s\n", in.Query, ns, pod, win)
			if len(parsed.Data.Result) == 0 {
				b.WriteString("no data\n")
			}
			for _, r := range parsed.Data.Result {
				fmt.Fprintf(&b, "container=%s value=%v\n", dash(r.Metric["container"]), r.Value[1])
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- find_similar_incidents

type SimilarIncidentsInput struct {
	Query string `json:"query" jsonschema:"Rule ID (e.g. K8S-OOM-001), pod name, or keywords"`
}

// NewFindSimilarIncidentsTool searches previously saved reports. The directory comes from
// $K8S_AGENT_REPORTS_DIR (default "reports") and is never model-controlled.
func NewFindSimilarIncidentsTool(dir string) Tool {
	return newTool("find_similar_incidents",
		"Searches previously generated incident reports for a rule ID, pod name or keywords and returns the best matching reports with matching lines. Use to spot repeat incidents.",
		true, objParams([]string{"query"}, map[string]ParameterSchema{"query": sp("Rule ID, pod name or keywords.")}),
		func(_ context.Context, in SimilarIncidentsInput) (string, error) {
			q := strings.TrimSpace(in.Query)
			if q == "" || len(q) > 100 {
				return "", fmt.Errorf("query must be 1-100 characters")
			}
			root := dir
			if root == "" {
				root = os.Getenv("K8S_AGENT_REPORTS_DIR")
			}
			if root == "" {
				root = "reports"
			}
			terms := strings.Fields(strings.ToLower(q))
			type hit struct {
				path  string
				score int
				rules map[string]bool
			}
			var hits []hit
			_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				switch strings.ToLower(filepath.Ext(path)) {
				case ".md", ".html", ".json", ".txt":
				default:
					return nil
				}
				if info, err := d.Info(); err != nil || info.Size() > 2<<20 {
					return nil
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return nil
				}
				// Only the path, a match count and rule IDs leave this tool: old reports hold raw log text,
				// which is untrusted and must not flow back into a prompt.
				h := hit{path: path, rules: map[string]bool{}}
				for _, line := range strings.Split(string(data), "\n") {
					low := strings.ToLower(line)
					for _, t := range terms {
						if strings.Contains(low, t) {
							h.score++
							break
						}
					}
				}
				for _, id := range ruleIDRe.FindAllString(string(data), -1) {
					h.rules[id] = true
				}
				if h.score > 0 {
					hits = append(hits, h)
				}
				return nil
			})
			if len(hits) == 0 {
				return "no similar past incidents found\n", nil
			}
			sort.Slice(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
			var b strings.Builder
			for i, h := range hits {
				if i == 5 {
					break
				}
				ids := make([]string, 0, len(h.rules))
				for id := range h.rules {
					ids = append(ids, id)
				}
				sort.Strings(ids)
				fmt.Fprintf(&b, "report=%s matches=%d rules=%s\n", h.path, h.score, dash(strings.Join(ids, ",")))
			}
			return b.String(), nil
		})
}

// ---------------------------------------------------------------- get_cloud_events

type CloudEventsInput struct {
	Node string `json:"node" jsonschema:"Kubernetes node name"`
}

// NewGetCloudEventsTool checks the cloud provider's view of a node's VM (AWS or GCP) via the provider CLI.
func NewGetCloudEventsTool(run CommandRunner) Tool {
	run = orRunner(run)
	return newTool("get_cloud_events",
		"Resolves a node's cloud instance (AWS or GCP via providerID) and reports its status checks and scheduled events (retirement, maintenance, preemption). Needs the aws or gcloud CLI.",
		true, objParams([]string{"node"}, map[string]ParameterSchema{"node": sp("Node name.")}),
		func(ctx context.Context, in CloudEventsInput) (string, error) {
			node, err := requireName("node", in.Node)
			if err != nil {
				return "", err
			}
			pid, err := kube(ctx, run, "get", "node", node, "-o", "jsonpath={.spec.providerID}")
			if err != nil {
				return "", err
			}
			pid = strings.TrimSpace(pid)
			idRe := regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
			switch {
			case strings.HasPrefix(pid, "aws://"):
				parts := strings.Split(strings.Trim(strings.TrimPrefix(pid, "aws://"), "/"), "/")
				if len(parts) < 2 {
					return "", fmt.Errorf("unexpected AWS providerID %q", pid)
				}
				zone, id := parts[len(parts)-2], parts[len(parts)-1]
				region := strings.TrimRight(zone, "abcdefghijklmnopqrstuvwxyz") // us-east-1a -> us-east-1
				if !idRe.MatchString(id) || !idRe.MatchString(region) || region == "" {
					return "", fmt.Errorf("unexpected AWS providerID %q", pid)
				}
				out, stderr, err := run(ctx, "aws", "ec2", "describe-instance-status", "--region", region, "--instance-ids", id, "--include-all-instances", "--output", "json")
				if err != nil {
					return "", fmt.Errorf("aws describe-instance-status failed: %s", firstNonEmpty(strings.TrimSpace(stderr), err.Error()))
				}
				var doc struct {
					InstanceStatuses []struct {
						InstanceState  struct{ Name string }                           `json:"InstanceState"`
						InstanceStatus struct{ Status string }                         `json:"InstanceStatus"`
						SystemStatus   struct{ Status string }                         `json:"SystemStatus"`
						Events         []struct{ Code, Description, NotBefore string } `json:"Events"`
					} `json:"InstanceStatuses"`
				}
				if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.InstanceStatuses) == 0 {
					return "", fmt.Errorf("no AWS status returned for %s", id)
				}
				s := doc.InstanceStatuses[0]
				var b strings.Builder
				fmt.Fprintf(&b, "provider=aws instance=%s state=%s instance_check=%s system_check=%s\n", id, s.InstanceState.Name, s.InstanceStatus.Status, s.SystemStatus.Status)
				if s.InstanceStatus.Status == "impaired" || s.SystemStatus.Status == "impaired" {
					b.WriteString("ERROR EC2 status check impaired\n")
				}
				for _, e := range s.Events {
					fmt.Fprintf(&b, "WARN scheduled event %s: %s (not before %s)\n", e.Code, e.Description, e.NotBefore)
				}
				return b.String(), nil
			case strings.HasPrefix(pid, "gce://"):
				parts := strings.Split(strings.TrimPrefix(pid, "gce://"), "/")
				if len(parts) != 3 || !idRe.MatchString(parts[0]) || !idRe.MatchString(parts[1]) || !idRe.MatchString(parts[2]) {
					return "", fmt.Errorf("unexpected GCE providerID %q", pid)
				}
				out, stderr, err := run(ctx, "gcloud", "compute", "instances", "describe", parts[2], "--project", parts[0], "--zone", parts[1], "--format=json")
				if err != nil {
					return "", fmt.Errorf("gcloud describe failed: %s", firstNonEmpty(strings.TrimSpace(stderr), err.Error()))
				}
				var doc struct {
					Status             string `json:"status"`
					LastStopTimestamp  string `json:"lastStopTimestamp"`
					LastStartTimestamp string `json:"lastStartTimestamp"`
					Scheduling         struct {
						Preemptible bool `json:"preemptible"`
					} `json:"scheduling"`
				}
				if err := json.Unmarshal([]byte(out), &doc); err != nil {
					return "", err
				}
				return fmt.Sprintf("provider=gcp instance=%s status=%s preemptible=%t last_start=%s last_stop=%s\n", parts[2], doc.Status, doc.Scheduling.Preemptible, dash(doc.LastStartTimestamp), dash(doc.LastStopTimestamp)), nil
			}
			return "", fmt.Errorf("unsupported or empty providerID %q (only aws:// and gce:// are supported)", pid)
		})
}

var ruleIDRe = regexp.MustCompile(`K8S-[A-Z]+-\d{3}`)

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
