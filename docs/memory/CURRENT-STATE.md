# Current state

Updated 2026-12-20.

## Works (tests pass offline)
- Rule engine, 9 fixture incidents, Markdown/HTML/JSON reports (new email-safe HTML template).
- ADK chat agent with 14 read-only tools (including CRD tools) and 7 guarded write tools.
- Model providers: Gemini (default), Amazon Bedrock, Claude on Vertex AI (`MODEL_PROVIDER`).
- Cluster login built in for EKS (`eks-token`) and GKE (`gke-token`). Sessions: Agent Runtime or memory.

## Not verified
- Nothing has been deployed or planned against a real AWS or Google Cloud account.
- No container image has been built (Docker was unavailable).
- Bedrock, Vertex Claude, GKE login, and CRD tools are covered by fake-backed tests only.

## Open
- AWS runs one replica with in-memory sessions. No database backend, by decision (docs/decisions/0003).
- The standalone CLI still supports only Gemini and OpenAI.
- Kubernetes RBAC for GKE beyond `roles/container.viewer` (see plans/cluster-auth.md).
- Nothing is committed or pushed yet.

Related repo: [k8s-incidents-agent-infra](https://github.com/hardik-aws/k8s-incidents-agent-infra) (AWS Terraform).
