# Plan: cluster credentials for the deployed agent

Status: partly done (2026-12-20). Built: `gke-token` login and `internal/cloudboot/gcp.go` (env `GKE_CLUSTER_NAME`, `GKE_CLUSTER_LOCATION`), Terraform variables `gke_cluster_*` and `roles/container.viewer` for the agent identity. Still open: Kubernetes RBAC bindings for finer access than the IAM viewer role, and private-endpoint networking.

## Problem
The deployed Vertex AI reasoning engine runs with `identity_type = AGENT_IDENTITY` and now has `kubectl`
in the image, but no kubeconfig. Every tool fails with a kubectl error.

## Approach (GKE, recommended)
Use the agent's own Google identity as the Kubernetes identity. No long-lived secrets.

1. **Terraform** (`gcp/single-project` in the infra repo)
   - Look up the target cluster (`data.google_container_cluster`), pass `K8S_CLUSTER_ENDPOINT`,
     `K8S_CLUSTER_CA` (base64) and `K8S_CLUSTER_NAME` as engine env vars.
   - Grant the agent principal (`spec[0].effective_identity`, already used in `iam.tf`)
     `roles/container.clusterViewer` (lets it call the cluster API as itself).
2. **Kubernetes RBAC** (new `deployment/k8s/rbac.yaml`, applied once per cluster)
   - `ClusterRole k8s-incidents-reader`: get/list/watch on pods, pods/log, events, nodes, services, endpoints,
     persistentvolumeclaims, persistentvolumes, configmaps, resourcequotas, namespaces; deployments, replicasets,
     statefulsets, daemonsets, jobs; ingresses, networkpolicies, horizontalpodautoscalers; `metrics.k8s.io` pods and nodes.
   - **Secrets:** `get_config_refs` needs `get secrets` just to check key names. Either bind that verb only in
     chosen namespaces (Role, not ClusterRole) or drop the secret key check. Default: no secrets access.
   - Bind to the agent's principal (user name = its Google identity).
   - Writes: separate `Role` per namespace in `K8S_AGENT_WRITE_NAMESPACES` (deployments patch/scale, pods delete);
     nodes patch only if node tools are enabled. Never bind in kube-system.
3. **Auth without gcloud**: add a `k8s-token` subcommand to `main.go` (same pattern as the existing `sleep` one)
   that prints a Kubernetes `ExecCredential` JSON using Application Default Credentials (`golang.org/x/oauth2/google`,
   already a dependency). Tokens refresh on every kubectl call, so nothing goes stale.
4. **Kubeconfig at startup**: a small `internal/kubeconfig` package writes `$KUBECONFIG` (default
   `/tmp/kubeconfig`) from the three env vars, with `exec: /agent k8s-token`. If the env vars are absent it does
   nothing (local dev keeps using your own kubeconfig). Dockerfile `KUBECONFIG` default changes to `/tmp/kubeconfig`
   (nonroot-writable; `/etc/...` is not).
5. **Fail clearly**: `defaultCommandRunner` adds a per-call timeout (20 s) and output cap, and a startup log line
   states which cluster and identity are in use (never the token).

## Alternatives
- **EKS:** exec plugin `aws eks get-token`; needs the aws CLI in the image and an IAM role mapping. Larger image, same shape.
- **Static kubeconfig secret:** simplest, but a long-lived credential in Secret Manager. Only for a read-only SA token with short expiry.
- **Client-go instead of kubectl:** removes the binary and subprocesses; large rewrite of every tool. Not now.

## Tests
- Unit: kubeconfig writer output (cluster, CA, exec stanza), missing-env no-op, `k8s-token` JSON shape (fake token source).
- Manual (needs a real cluster): `kubectl auth can-i --list` as the agent identity; confirm it can read pods and cannot read secrets or delete anything.

## Risks / open questions
- Does Vertex AI Agent Identity token carry the scopes GKE needs? (must verify in a sandbox cluster first.)
- Agent reaches the cluster API over the public endpoint unless the cluster is private; check authorized networks.
- Read access still exposes pod logs to the model: acceptable only if logs hold no secrets; keep redaction in mind.

## Order of work
1. Sandbox cluster check of identity and scopes. 2. RBAC manifest. 3. `k8s-token` + kubeconfig writer + tests.
4. Terraform wiring. 5. Runner timeout/output cap. 6. Deploy to a non-prod cluster, run one investigation end to end.
