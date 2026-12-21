# Session log

## 2026-12-20
- Split the AWS Terraform into `k8s-incidents-agent-infra`; removed Cognito (internal ALB, optional OIDC, IAM auth for AgentCore).
- Replaced the Gemini API key with Bedrock on AWS and Vertex AI on Google Cloud (`MODEL_PROVIDER`).
- Added GKE login, PostgreSQL sessions, a Bedrock adapter, and a redesigned HTML report.
- Created both GitHub repos (private, empty), cloned them under `github/`, added `CLAUDE.md` and docs index.
