# k8s-investigator

Finds the root cause of a failing Kubernetes pod. It reads logs, events, rollout history and node state with read-only `kubectl`, matches them to a rule engine, and writes a Markdown, HTML or JSON report. It works offline; an LLM is optional.

Deployment code (AWS and Google Cloud) lives in [k8s-incidents-agent-infra](https://github.com/hardik-aws/k8s-incidents-agent-infra).

## Install in Claude Code

This repo is a Claude Code plugin marketplace (`k8s-incidents`). More agents will be added to it later, so add the marketplace once and install each agent from it. Needs Go and `kubectl`.

```bash
/plugin marketplace add hardik-aws/k8s-incidents-agent
/plugin install k8s-investigator@k8s-incidents
```

Then ask Claude to investigate a pod, or use the `investigate-pod` skill. It runs read-only `kubectl` against your current context.

## Run locally

```bash
go run ./cmd/k8s-investigator --pod <pod> -n <namespace> --provider none      # live pod, rules only
go run ./cmd/k8s-investigator --input examples/oomkilled.log -p demo -n demo  # offline
agents-cli playground                                                         # chat UI, needs a model
```

Add `--format html --out report.html` for an HTML report.

## Deploy

Terraform lives in [k8s-incidents-agent-infra](https://github.com/hardik-aws/k8s-incidents-agent-infra). Build the image here, push it, apply there.

| Cloud | Image | Terraform | Model |
|---|---|---|---|
| AWS | `Dockerfile.aws` (ARM64 for AgentCore) | `aws/agentcore`, `aws/ecs` or `aws/eks` | `MODEL_PROVIDER=bedrock` |
| Google Cloud | `Dockerfile` | `gcp/single-project` | `gemini` (default) or `vertex-claude` |

AWS AgentCore example, from the infra repo's `aws/agentcore`:

```bash
terraform apply -target=aws_ecr_repository.agent
docker buildx build --platform linux/arm64 -f <agent-repo>/Dockerfile.aws -t "${ECR}:latest" --push <agent-repo>
terraform apply
terraform destroy   # remove everything
```

Each infra folder has its own README with variables and costs.

## Tools

| Tool | Purpose |
|---|---|
| `get_pod_status` | Pod phase, container state, restarts, exit codes |
| `get_pod_logs` | Current or previous container logs |
| `get_pod_events` | Scheduling, image pull, probe, OOM and mount events |
| `get_deployment_history` | Rollout revisions and recent image changes |
| `get_node_info` | Node conditions, capacity, taints, usage |
| `get_pod_resources` | CPU and memory usage against requests and limits |
| `get_workload_spec` | Probes, resources, env var names, volumes |
| `get_config_refs` | Missing ConfigMaps, Secrets or keys (values never shown) |
| `get_service_endpoints` | Ready and not-ready Service endpoints |
| `get_ingress_status` | Ingress rules, backends, load balancer address |
| `get_network_policies` | Policies that select a pod |
| `get_pvc_info` | Volume binding, StorageClass, mount events |
| `get_hpa_status` | Autoscaler replicas and conditions |
| `get_namespace_overview` | Unhealthy pods, warnings, quota use |
| `get_recent_changes` | Workloads changed in the last N minutes |
| `get_cloud_events` | AWS or GCP instance checks and maintenance events |
| `query_metrics` | Named Prometheus queries (`PROMETHEUS_URL`) |
| `find_similar_incidents` | Past reports matching a rule, pod or keyword |
| `list_crds`, `get_custom_resource`, `find_unhealthy_custom_resources`, `get_owner_chain` | Custom resources (KEDA, Karpenter and others): health, conditions, owners. Never prints `spec` |
| `investigate_pod_and_generate_report`, `generate_html_report` | Run the full investigation and write the report |
| `restart_deployment`, `scale_deployment`, `rollback_deployment`, `delete_pod`, `cordon_node`, `uncordon_node`, `check_dns` | Fixes and probes. Off by default: set `K8S_AGENT_WRITE_NAMESPACES`; dry run unless `K8S_AGENT_ALLOW_WRITES=true`; chat asks to confirm |

## Models

The CLI takes `--provider none|gemini|openai`. The chat agent reads `MODEL_PROVIDER`:

| Value | Needs |
|---|---|
| `gemini` (default) | `GEMINI_API_KEY`, or none on Google Cloud |
| `bedrock` | `BEDROCK_MODEL_ID`, `BEDROCK_REGION`, and an AWS role |
| `vertex-claude` | `CLAUDE_MODEL`, `GOOGLE_CLOUD_PROJECT`, and Application Default Credentials |

## Develop

```bash
go build ./... && go vet ./... && go test ./...
```

Images: `Dockerfile` (GKE), `Dockerfile.aws`. Architecture and repo rules: [CLAUDE.md](CLAUDE.md).
