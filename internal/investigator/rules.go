package investigator

import (
	"regexp"

	"github.com/hardikshah/k8s-incidents-agent/internal/model"
)

type patternMatch struct {
	re     *regexp.Regexp
	reason string
}

// Rule defines a declarative Kubernetes failure signature and its remediation playbook.
type Rule struct {
	ID             string
	Title          string
	Category       string
	Severity       model.Severity
	BaseConfidence float64
	// CausalRank orders underlying causes (higher = closer to root cause, lower = downstream symptom).
	CausalRank   int
	Patterns     []patternMatch
	Summary      string
	RootCause    string
	ImmediateFix []string
	Verification []string
	Prevention   []string
}

func defaultRules() []Rule {
	return []Rule{
		{
			ID:             "K8S-OOM-001",
			Title:          "Container OOMKilled (Memory Exhaustion)",
			Category:       "Resource Limits",
			Severity:       model.SeverityCritical,
			BaseConfidence: 0.95,
			CausalRank:     95,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)\bOOMKilled\b`), "Kubernetes reported OOMKilled termination reason"},
				{regexp.MustCompile(`(?i)exit\s*code[:\s]+137\b`), "Process terminated with SIGKILL (exit code 137)"},
				{regexp.MustCompile(`(?i)(cannot allocate memory|runtime:\s*out of memory|fatal error:\s*out of memory|java\.lang\.OutOfMemoryError|Allocation failed - JavaScript heap out of memory)`), "Runtime reported memory allocation exhaustion"},
				{regexp.MustCompile(`(?i)memory cgroup out of memory|killed process \d+ .* total-vm`), "Linux cgroup OOM killer terminated the container process"},
			},
			Summary:   "The container exceeded its configured memory limit (or node memory capacity) and was terminated by the kernel OOM killer.",
			RootCause: "Container working-set memory grew beyond `resources.limits.memory`, triggering cgroup OOMKill (exit code 137).",
			ImmediateFix: []string{
				"Inspect previous termination reason and current limits: `kubectl describe pod <pod> -n <namespace>`",
				"Increase `spec.containers[].resources.limits.memory` and align `requests.memory` in the Deployment/StatefulSet.",
				"If using JVM/Go/Node, cap runtime heap below the container limit (e.g. `GOMEMLIMIT`, `-XX:MaxRAMPercentage=75.0`, `--max-old-space-size`).",
			},
			Verification: []string{
				"Check pod restarts stay at 0 and `Last State` is no longer `OOMKilled`: `kubectl get pod <pod> -n <namespace> -w`",
				"Monitor live memory usage: `kubectl top pod <pod> -n <namespace> --containers`",
			},
			Prevention: []string{
				"Configure runtime memory soft-limits (e.g. `GOMEMLIMIT` at ~80% of cgroup limit) so GC runs aggressively before hitting OOM.",
				"Add Vertical Pod Autoscaler (VPA) in recommendation mode or set Prometheus alerts on `container_memory_working_set_bytes / container_spec_memory_limit_bytes > 0.85`.",
				"Add load/soak tests in CI to catch memory leaks or unbounded caches/buffers before release.",
			},
		},
		{
			ID:             "K8S-CFG-002",
			Title:          "Missing ConfigMap, Secret, or Environment Configuration",
			Category:       "Configuration",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.92,
			CausalRank:     92,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)CreateContainerConfigError`), "Kubelet failed to assemble container environment/volumes"},
				{regexp.MustCompile(`(?i)(secret|configmap)\s+"?[^"]+"?\s+not found`), "Referenced Secret or ConfigMap is missing in the namespace"},
				{regexp.MustCompile(`(?i)couldn't find key\s+\S+\s+in\s+(Secret|ConfigMap)`), "Expected key is missing from Secret or ConfigMap"},
				{regexp.MustCompile(`(?i)(missing required env|environment variable .* (not set|is required|missing)|failed to load config)`), "Application failed startup due to missing configuration"},
			},
			Summary:   "The pod cannot start or initialize because a required ConfigMap, Secret, key, or environment variable is absent.",
			RootCause: "Mismatch between the pod spec's `envFrom`/`valueFrom`/volume references and the ConfigMaps or Secrets deployed in the target namespace.",
			ImmediateFix: []string{
				"Inspect the exact missing object or key: `kubectl describe pod <pod> -n <namespace>`",
				"Verify the Secret/ConfigMap exists in the same namespace: `kubectl get configmap,secret -n <namespace>`",
				"Create or patch the missing Secret/ConfigMap or fix the key name in the Deployment manifest, then rollout restart.",
			},
			Verification: []string{
				"Confirm pod moves past `CreateContainerConfigError` to `Running`: `kubectl get pod <pod> -n <namespace>`",
			},
			Prevention: []string{
				"Validate Helm/Kustomize manifests with `kubeconform` or `helm template` + schema/reference checks in CI.",
				"Avoid manual out-of-band Secret/ConfigMap creation; manage config declaratively via GitOps or External Secrets Operator.",
				"Fail fast with clear startup config validation and mark non-optional keys explicitly.",
			},
		},
		{
			ID:             "K8S-IMG-003",
			Title:          "ImagePullBackOff / Container Image Retrieval Failure",
			Category:       "Image Registry",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.94,
			CausalRank:     94,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)(ImagePullBackOff|ErrImagePull)`), "Kubelet cannot pull container image"},
				{regexp.MustCompile(`(?i)(manifest unknown|repository does not exist|pull access denied|unauthorized:\s*authentication required|failed to pull and unpack image)`), "Registry rejected image pull due to missing tag/repo or invalid credentials"},
			},
			Summary:   "Kubernetes could not pull the container image from the registry.",
			RootCause: "The specified image tag does not exist, the image URI has a typo, or `imagePullSecrets` / node IAM credentials lack pull permissions.",
			ImmediateFix: []string{
				"Check the exact image URI and registry error: `kubectl describe pod <pod> -n <namespace>`",
				"Verify image tag exists in the registry and matches the node architecture (e.g. `linux/amd64` vs `linux/arm64`).",
				"Verify `imagePullSecrets` exists in the pod's namespace and is referenced by the Pod or ServiceAccount.",
			},
			Verification: []string{
				"Watch kubelet pull and start the container: `kubectl get events -n <namespace> --field-selector involvedObject.name=<pod>`",
			},
			Prevention: []string{
				"Pin immutable image digests (`image@sha256:...`) instead of mutable tags like `:latest`.",
				"Run `docker manifest inspect` / registry verification in CI before deploying manifests.",
				"Automate registry credential rotation (or use workload identity / IRSA / GKE Workload Identity) instead of static pull secrets.",
			},
		},
		{
			ID:             "K8S-RBAC-004",
			Title:          "RBAC or Kubernetes API Permission Denied",
			Category:       "Security & RBAC",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.90,
			CausalRank:     90,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)User\s+"system:serviceaccount:[^"]+"\s+cannot\s+\w+\s+resource`), "ServiceAccount lacks RBAC permissions for a Kubernetes API call"},
				{regexp.MustCompile(`(?i)(403 Forbidden|is forbidden:\s*User|rbac.*forbidden|permission denied)`), "Request rejected with authorization/permission error"},
			},
			Summary:   "The workload's ServiceAccount or process lacks permissions required for its operation.",
			RootCause: "Missing or overly narrow `Role`/`ClusterRole` or `RoleBinding`/`ClusterRoleBinding` (or filesystem/OS capability restriction).",
			ImmediateFix: []string{
				"Identify the ServiceAccount and denied verb/resource from the log message.",
				"Test current permissions: `kubectl auth can-i <verb> <resource> --as=system:serviceaccount:<namespace>:<sa> -n <namespace>`",
				"Update the `Role`/`ClusterRole` and bind it to the pod's `serviceAccountName`.",
			},
			Verification: []string{
				"Re-run `kubectl auth can-i ...` and confirm 403 errors cease in pod logs.",
			},
			Prevention: []string{
				"Assign a dedicated `ServiceAccount` per workload with least-privilege RBAC defined alongside the Deployment chart.",
				"Include RBAC permission tests (`kubectl auth can-i`) in staging/smoke-test pipelines.",
			},
		},
		{
			ID:             "K8S-DNS-005",
			Title:          "DNS / CoreDNS Service Discovery Failure",
			Category:       "Networking & DNS",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.90,
			CausalRank:     88,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)(no such host|NXDOMAIN|Temporary failure in name resolution|Could not resolve host|bad address\s+\S+|getaddrinfo.*(EAI_AGAIN|ENOTFOUND))`), "DNS hostname resolution failed"},
				{regexp.MustCompile(`(?i)lookup\s+\S+\s+on\s+\d+\.\d+\.\d+\.\d+:53`), "DNS lookup to cluster DNS (port 53) failed or timed out"},
				{regexp.MustCompile(`(?i)(i/o timeout.*:53|connection refused.*:53)`), "Connection to CoreDNS / kube-dns on port 53 failed"},
			},
			Summary:   "The container failed to resolve internal service or external hostnames via cluster DNS.",
			RootCause: "Incorrect service FQDN/namespace, CoreDNS pod/endpoint degradation, or a NetworkPolicy blocking egress UDP/TCP port 53.",
			ImmediateFix: []string{
				"Check CoreDNS health and logs: `kubectl get pods -n kube-system -l k8s-app=kube-dns` and `kubectl logs -n kube-system -l k8s-app=kube-dns`",
				"Verify target Service exists and inspect DNS from a debug pod: `kubectl exec -it <pod> -n <namespace> -- nslookup <service>.<namespace>.svc.cluster.local`",
				"Check `NetworkPolicy` in the namespace to ensure egress to `kube-system` UDP/TCP port 53 is allowed.",
			},
			Verification: []string{
				"Confirm `nslookup` resolves the target service IP and application logs no longer report `no such host`.",
			},
			Prevention: []string{
				"Use full Kubernetes DNS names (`<svc>.<ns>.svc.cluster.local`) for cross-namespace calls.",
				"Deploy CoreDNS with PodAntiAffinity, >=2 replicas, and NodeLocal DNSCache for high-QPS clusters.",
				"Include standard DNS egress rules in base NetworkPolicy templates and monitor `coredns_dns_responses_total{rcode=\"SERVFAIL\"}`.",
			},
		},
		{
			ID:             "K8S-DEP-006",
			Title:          "Upstream / Database Dependency Connection Failure",
			Category:       "Dependencies & Networking",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.86,
			CausalRank:     85,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)(dial tcp [^:]+:\d+:\s*connect:\s*connection refused|ECONNREFUSED)`), "TCP connection to upstream host/port was refused"},
				{regexp.MustCompile(`(?i)(dial tcp .* i/o timeout|context deadline exceeded.*(sql|db|redis|postgres|mysql|grpc|http))`), "Connection or query to upstream dependency timed out"},
				{regexp.MustCompile(`(?i)(too many connections|SQLSTATE|FATAL:\s*password authentication failed|connection reset by peer|503 Service Unavailable)`), "Database or upstream service returned connection/availability errors"},
			},
			Summary:   "The application cannot reach or maintain healthy connections to a downstream database, cache, or upstream service.",
			RootCause: "Target service/database has no ready endpoints, is overloaded/saturated, or traffic is blocked by NetworkPolicy/security groups.",
			ImmediateFix: []string{
				"Check target Service endpoints: `kubectl get endpoints <upstream-svc> -n <namespace>`",
				"Verify target service pods are Running/Ready and inspect their logs for overload or crash states.",
				"Verify connection strings, credentials, and `NetworkPolicy` rules between source and target pods.",
			},
			Verification: []string{
				"Confirm `kubectl get endpoints` lists active pod IPs and application reconnects cleanly without `connection refused` or timeouts.",
			},
			Prevention: []string{
				"Implement startup/connection retry with exponential backoff + jitter instead of crashing immediately on transient dependency startup order.",
				"Separate `readinessProbe` (dependency-aware or traffic-gating) from `livenessProbe` (process-only) to avoid cascading pod restarts.",
				"Configure connection pooling limits and circuit breakers for databases and upstream APIs.",
			},
		},
		{
			ID:             "K8S-TLS-007",
			Title:          "TLS / Certificate Verification Failure",
			Category:       "Security & TLS",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.90,
			CausalRank:     86,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)x509:\s*certificate (signed by unknown authority|has expired|is not valid|doesn't match)`), "TLS x509 certificate validation failed"},
				{regexp.MustCompile(`(?i)(tls:\s*bad certificate|SSLHandshakeException|UNABLE_TO_VERIFY_LEAF_SIGNATURE)`), "TLS handshake rejected peer certificate"},
			},
			Summary:   "TLS handshake failed due to an untrusted CA, expired certificate, or SAN hostname mismatch.",
			RootCause: "Missing CA bundle in container trust store, expired TLS Secret, or request hostname mismatch against certificate SANs.",
			ImmediateFix: []string{
				"Inspect the certificate chain and expiry: `kubectl get secret <tls-secret> -n <namespace> -o jsonpath='{.data.tls\\.crt}' | base64 -d | openssl x509 -noout -text`",
				"Renew the certificate (or trigger `cert-manager` renewal) or mount the internal CA bundle into `/etc/ssl/certs`.",
			},
			Verification: []string{
				"Verify TLS handshake succeeds from the cluster and `x509` errors disappear from logs.",
			},
			Prevention: []string{
				"Automate certificate lifecycle with `cert-manager` and alert when certificate expiry is < 14 days.",
				"Mount organizational CA certificates consistently via a shared ConfigMap or base image build.",
			},
		},
		{
			ID:             "K8S-STG-008",
			Title:          "Storage / PVC Volume Mount or Disk Failure",
			Category:       "Storage",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.91,
			CausalRank:     87,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)(FailedMount|FailedAttachVolume|Unable to attach or mount volumes|Multi-Attach error for volume)`), "Kubelet failed to attach or mount persistent volume"},
				{regexp.MustCompile(`(?i)(no space left on device|ENOSPC)`), "Container filesystem is full"},
			},
			Summary:   "Pod volume attachment/mounting failed or container storage ran out of space.",
			RootCause: "RWO volume still attached to another node (`Multi-Attach`), unbound PVC, CSI driver failure, or exhausted ephemeral/PVC disk space.",
			ImmediateFix: []string{
				"Inspect PVC/PV status and volume events: `kubectl get pvc -n <namespace>` and `kubectl describe pod <pod> -n <namespace>`",
				"For `Multi-Attach` on terminating pods, ensure the old pod/VolumeAttachment is cleaned up cleanly before rescheduling.",
				"For `ENOSPC`, clear stale temp files/logs or expand the PVC storage size if the StorageClass supports `allowVolumeExpansion`.",
			},
			Verification: []string{
				"Confirm PVC status is `Bound` and pod events show `SuccessfulAttachVolume` / `Mounted`.",
			},
			Prevention: []string{
				"Set `resources.limits.ephemeral-storage` and route logs to stdout/stderr rather than local files.",
				"Use `ReadWriteMany` (RWX) storage for multi-replica pods sharing a volume, or `StatefulSet` for per-pod RWO PVCs.",
				"Alert on PVC utilization > 80% (`kubelet_volume_stats_used_bytes / kubelet_volume_stats_capacity_bytes`).",
			},
		},
		{
			ID:             "K8S-SCH-009",
			Title:          "Pod Scheduling Failure or Node Resource Pressure",
			Category:       "Scheduling & Capacity",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.91,
			CausalRank:     89,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)(FailedScheduling|0/\d+\s+nodes are available)`), "Scheduler could not place the pod on any node"},
				{regexp.MustCompile(`(?i)(Insufficient cpu|Insufficient memory|didn't match Pod's node affinity|node\(s\) had untolerated taint)`), "Nodes lack requested resources or reject pod taints/affinity"},
				{regexp.MustCompile(`(?i)(Evicted|The node was low on resource|DiskPressure|MemoryPressure|PIDPressure)`), "Node resource pressure caused pod eviction"},
			},
			Summary:   "Kubernetes could not schedule the pod or evicted it due to node pressure.",
			RootCause: "Cluster lacks allocatable CPU/memory, node taints/affinity constraints exclude all nodes, or node disk/memory pressure triggered kubelet eviction.",
			ImmediateFix: []string{
				"Inspect scheduler reason or eviction message: `kubectl describe pod <pod> -n <namespace>`",
				"Check node capacity and conditions: `kubectl describe nodes | grep -E 'Name:|Taints:|Allocated resources|Pressure'`",
				"Right-size overly large resource requests, adjust nodeSelector/tolerations, or scale node pools.",
			},
			Verification: []string{
				"Confirm pod reaches `Scheduled` and `Running`: `kubectl get pod <pod> -n <namespace> -o wide`",
			},
			Prevention: []string{
				"Enable Cluster Autoscaler / Karpenter with headroom capacity and PriorityClasses for critical workloads.",
				"Set realistic `requests` based on P95 usage (avoid inflating requests unnecessarily) and configure PodDisruptionBudgets.",
			},
		},
		{
			ID:             "K8S-NODE-012",
			Title:          "Node NotReady or Unhealthy Kubelet",
			Category:       "Node Health",
			Severity:       model.SeverityCritical,
			BaseConfidence: 0.93,
			CausalRank:     93,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)(\bNotReady\b|NodeNotReady|NodeStatusUnknown|Kubelet stopped posting node status)`), "Node transitioned to NotReady or kubelet stopped posting status"},
				{regexp.MustCompile(`(?i)node condition Ready\s+(False|Unknown)`), "Node Ready condition is False or Unknown"},
			},
			Summary:   "The host Kubernetes node is NotReady or its kubelet stopped reporting heartbeats.",
			RootCause: "Node kubelet service stopped/crashed, container runtime/PLEG hung, host disk/memory exhausted, or node lost network/API server connectivity.",
			ImmediateFix: []string{
				"Inspect node conditions and events: `kubectl describe node <node>` and `kubectl get nodes -o wide`",
				"Cordon the unhealthy node to block new scheduling: `kubectl cordon <node>`",
				"Inspect host `kubelet` logs, container runtime, and disk usage (`systemctl status kubelet`, `journalctl -u kubelet -n 100`, `df -h`) via SSH/SSM, or drain and replace the node.",
			},
			Verification: []string{
				"Confirm node transitions back to `Ready` (or workloads reschedule onto healthy `Ready` nodes): `kubectl get nodes -o wide`",
			},
			Prevention: []string{
				"Configure Node Auto-Repair / Managed Node Group health checks and alert when `kube_node_status_condition{condition=\"Ready\",status!=\"true\"}` fires.",
				"Enable kubelet image GC and eviction thresholds (`nodefs.available`, `imagefs.available`) with log rotation on `/var/lib/containerd` and `/var/log`.",
			},
		},
		{
			ID:             "K8S-PRB-010",
			Title:          "Liveness or Readiness Probe Failure",
			Category:       "Health Probes",
			Severity:       model.SeverityMedium,
			BaseConfidence: 0.85,
			CausalRank:     50,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)(Liveness probe failed|Readiness probe failed|Startup probe failed)`), "Kubelet health probe failed"},
				{regexp.MustCompile(`(?i)\[Unhealthy\]|HTTP probe failed with statuscode:\s*[45]\d\d`), "Container failed kubelet HTTP/TCP/exec health check"},
			},
			Summary:   "Kubelet marked the container unhealthy because its readiness, liveness, or startup probe failed or timed out.",
			RootCause: "Application startup took longer than `initialDelaySeconds`, health endpoint returned 5xx/refused connection, or event loop/CPU throttling starved probe responses.",
			ImmediateFix: []string{
				"Inspect probe configuration and failure details: `kubectl describe pod <pod> -n <namespace>`",
				"Test the health endpoint directly from inside the pod: `kubectl exec <pod> -n <namespace> -- curl -i localhost:<port><path>`",
				"Add a `startupProbe` for slow-booting apps or tune `timeoutSeconds` / `failureThreshold`.",
			},
			Verification: []string{
				"Confirm `Ready` condition transitions to `True` (`1/1`) and `Unhealthy` events stop.",
			},
			Prevention: []string{
				"Use `startupProbe` for initialization instead of inflating `livenessProbe.initialDelaySeconds`.",
				"Keep `livenessProbe` lightweight (in-process health only; never depend on external DB calls) to avoid cascading restarts.",
				"Avoid overly tight CPU limits that cause CFS throttling during health-check intervals.",
			},
		},
		{
			ID:             "K8S-CLB-011",
			Title:          "CrashLoopBackOff / Container Process Crash",
			Category:       "Container Lifecycle",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.85,
			CausalRank:     30,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)(CrashLoopBackOff|Back-off restarting failed container)`), "Kubelet entered CrashLoopBackOff due to repeated container exits"},
				{regexp.MustCompile(`(?i)(panic:|fatal error:|segmentation fault|SIGSEGV|exit\s*code[:\s]+[1-9]\d*|exited with code [1-9]\d*)`), "Container process crashed with non-zero exit or unhandled panic"},
			},
			Summary:   "The container repeatedly crashed shortly after startup, putting the pod into CrashLoopBackOff.",
			RootCause: "Unhandled runtime panic, fatal startup error, or upstream dependency/configuration failure causing immediate non-zero container exit.",
			ImmediateFix: []string{
				"Inspect the crashed container's previous logs: `kubectl logs <pod> -n <namespace> --previous`",
				"Check termination exit code and reason: `kubectl get pod <pod> -n <namespace> -o jsonpath='{.status.containerStatuses[0].lastState}'`",
				"Address the underlying exception/panic or misconfiguration revealed in the stack trace above.",
			},
			Verification: []string{
				"Deploy fix and verify container stays `Running` with `RESTARTS` remaining stable over several minutes.",
			},
			Prevention: []string{
				"Add startup smoke tests and defensive error handling with clear structured error messages before `os.Exit(1)`.",
				"Configure `terminationMessagePolicy: FallbackToLogsOnError` so termination reasons appear directly in `kubectl describe pod`.",
			},
		},
		{
			ID:             "K8S-EVT-013",
			Title:          "Pod Evicted Under Node Resource Pressure",
			Category:       "Node Health",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.90,
			CausalRank:     91,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)(\bEvicted\b|The node was low on resource)`), "Kubelet evicted the pod because the node ran low on a resource"},
				{regexp.MustCompile(`(?i)(DiskPressure|MemoryPressure|PIDPressure|ephemeral-storage)`), "Node reported resource pressure or the pod exceeded ephemeral storage"},
			},
			Summary:   "The kubelet evicted the pod because the node was short on disk, memory or process IDs.",
			RootCause: "The pod wrote more ephemeral data (logs, temp files, emptyDir) than the node could spare, or it had no resource requests so it was first in line for eviction.",
			ImmediateFix: []string{
				"See what ran out: `kubectl describe pod <pod> -n <namespace>` and `kubectl describe node <node>`",
				"Set `resources.requests` and `limits` for `ephemeral-storage` and `memory`, and move large temp data to a volume.",
				"Clean up evicted pods: `kubectl delete pod --field-selector=status.phase=Failed -n <namespace>`",
			},
			Verification: []string{
				"Confirm the node condition is clear and the replacement pod stays `Running`: `kubectl get nodes` and `kubectl get pod -n <namespace>`",
			},
			Prevention: []string{
				"Set ephemeral-storage requests and limits on every container, and rotate or ship logs off the node.",
				"Alert on node `DiskPressure` and on `kubelet_volume_stats_available_bytes`.",
			},
		},
		{
			ID:             "K8S-QTA-014",
			Title:          "ResourceQuota or LimitRange Blocks Pod Creation",
			Category:       "Scheduling & Quota",
			Severity:       model.SeverityHigh,
			BaseConfidence: 0.92,
			CausalRank:     90,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)exceeded quota`), "Namespace ResourceQuota rejected the pod"},
				{regexp.MustCompile(`(?i)(FailedCreate.*forbidden|maximum (cpu|memory) usage per (Container|Pod)|limited:\s*\S+=)`), "Pod creation was refused by quota or limit range"},
			},
			Summary:   "The namespace ResourceQuota or LimitRange refused to create the pod, so no replica starts.",
			RootCause: "The namespace has used up its quota for CPU, memory or object count, or the pod asks for more than a LimitRange allows.",
			ImmediateFix: []string{
				"Compare usage and limits: `kubectl describe resourcequota -n <namespace>` and `kubectl describe limitrange -n <namespace>`",
				"Lower the pod's requests and limits, free capacity by scaling down unused workloads, or ask for a larger quota.",
			},
			Verification: []string{
				"Confirm the ReplicaSet creates pods: `kubectl get rs,pods -n <namespace>` shows no `FailedCreate` events.",
			},
			Prevention: []string{
				"Alert when quota usage passes 80% and review quotas when a rollout raises resource limits.",
			},
		},
		{
			ID:             "K8S-FS-015",
			Title:          "Read-Only Filesystem or Permission Denied on Write",
			Category:       "Security Context",
			Severity:       model.SeverityMedium,
			BaseConfidence: 0.88,
			CausalRank:     70,
			Patterns: []patternMatch{
				{regexp.MustCompile(`(?i)read-only file system`), "Process tried to write to a read-only filesystem"},
				{regexp.MustCompile(`(?i)(permission denied.*(open|mkdir|write|create)|EACCES.*(open|mkdir|write))`), "Process was denied write access to a path"},
			},
			Summary:   "The container cannot write to a path it needs, usually after a security hardening change.",
			RootCause: "`readOnlyRootFilesystem: true`, a non-root user, a mount without write access, or a volume remounted read-only after disk errors, while the app writes to a directory that is not backed by a writable volume.",
			ImmediateFix: []string{
				"Mount a writable `emptyDir` at the path the app writes to (often `/tmp` or the data directory).",
				"Check the security context: `kubectl get pod <pod> -n <namespace> -o jsonpath='{.spec.securityContext} {.spec.containers[*].securityContext}'`",
				"Set `fsGroup` or `runAsUser` so the volume is owned by the user the container runs as.",
			},
			Verification: []string{
				"Confirm the container starts and stops logging write errors: `kubectl logs <pod> -n <namespace>`",
			},
			Prevention: []string{
				"Test hardening changes (read-only root filesystem, non-root) in staging with the same volume mounts.",
			},
		},
	}
}
