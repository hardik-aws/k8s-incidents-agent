# 0001. Three AWS deployment options

Date: 2026-12-20. Status: accepted. Partly superseded by [0002](0002-split-infra-repo-and-drop-cognito.md): the Terraform moved to the infra repo, Cognito was dropped, and the Gemini key was replaced by Bedrock.

## Context
The agent must run on AWS as well as locally and on Google Cloud. Teams differ: some want a shared chat UI, some run one cluster, some want an API.

## Decision
Ship three standalone Terraform samples under `deployment/terraform/aws/`: ECS on Fargate, inside EKS, and AgentCore Runtime behind API Gateway. All use one distroless image (`Dockerfile.aws`) and read-only cluster access. AWS login, secret loading and kubeconfig creation live in the Go binary so the image has no shell or AWS CLI.

## Consequences
- Smaller attack surface and fewer image CVEs; the agent binary now depends on the AWS SDK for Go v2.
- AgentCore is limited by the API Gateway HTTP API 30 second timeout.
- Gemini remains the only model, so all options need internet egress and a Gemini API key.
- No sample has been applied to a real account yet.
