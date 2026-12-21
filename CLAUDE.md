# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

A Go agent that investigates Kubernetes incidents with `kubectl`, a rule engine and an optional LLM, and writes Markdown/HTML/JSON reports. It ships two front ends over the same tools: a standalone CLI (`cmd/k8s-investigator`) and a Google ADK chat agent (`app/`, served by `main.go`). AWS Terraform lives in the sibling repo [k8s-incidents-agent-infra](https://github.com/hardik-aws/k8s-incidents-agent-infra); this repo builds the image it deploys. Go module `github.com/hardikshah/k8s-incidents-agent`, Go 1.27, ADK for Go v2.

## Commands

```bash
go build ./... && go vet ./...
go test ./...                                   # unit tests, all offline
go test ./internal/investigator -run TestFixtureEval -v   # offline eval: 20 fixture incidents, logs the top-1 score; every rule must have a case (add fixtures under eval/fixtures/<ns>/<pod>/)
gofmt -l .                                      # must print nothing
make lint                                       # golangci-lint (build tags e2e, load)
make test                                       # go test -tags=e2e ./... (needs a running agent)
make load-test                                  # e2e/load_test against http://127.0.0.1:8000
claude plugin validate .                        # after editing .claude-plugin, agents/ or skills/
agents-cli playground                           # local chat UI on 127.0.0.1
K8S_FIXTURES_DIR=eval/fixtures agents-cli eval run
go run ./cmd/k8s-investigator --pod <pod> -n <ns> --provider none   # CLI, rules only
```

`.env` is read at startup; never read or edit it. Copy `.env.example` by hand.

## Architecture

- **`internal/tools`** is the shared core. Each tool wraps a `kubectl` call behind a `Runner`, so tests inject a fake runner or the fixture registry (`K8S_FIXTURES_DIR`) instead of a cluster. `ExtraReadTools` (write_tools.go) lists the read-only diagnostics (including the CRD tools in `diag_crd.go`); write tools are separate, guarded by `WriteGuardFromEnv` (`K8S_AGENT_WRITE_NAMESPACES`, `K8S_AGENT_ALLOW_WRITES`, `K8S_AGENT_WRITE_NODES`, `K8S_AGENT_AUDIT_LOG`).
- **`internal/investigator`** runs the deterministic rules over logs and tool output, builds the causal chain and `synthesizeReport`. It works with no network and no LLM. `eval_test.go` is the regression suite for rule selection.
- **`internal/report`** renders a `model.InvestigationReport` as Markdown, JSON or HTML. The HTML template is a single email-safe page in `html.go` (tables, no CSS grid or variables, dark-mode media query); `formatter_test.go` asserts on its section titles and class names.
- **`internal/llm`** is the CLI's Gemini/OpenAI client (`--provider`). It is separate from the ADK path below.
- **`app/`** is the ADK agent: `agent.go` wires the tools and prompt, `newLLM` picks the model from `MODEL_PROVIDER` (`gemini` default, `bedrock`, `vertex-claude`). `internal/bedrockmodel` implements ADK's `model.LLM` on the Bedrock Converse API (no streaming; tool results are matched to calls by id). Write tools use ADK human-in-the-loop confirmation.
- **Sessions** (`sessions/`): Agent Runtime if `GOOGLE_CLOUD_AGENT_ENGINE_ID`, else in memory (one replica only; no database backend by design).
- **`main.go`** (root, thin wiring; `go build .` is what both Dockerfiles run) starts the ADK launcher. Modes: web UI (`web ... webui a2a`), `agentcore` (adds the `/ping` + `/invocations` adapter from `internal/agentcore` on :8080, proxying to the local ADK API at `-path_prefix /`; write-tool confirmations cannot be answered over it), and `eks-token` / `gke-token` (kubectl exec-credential plugins). `internal/cloudboot` (`aws.go`, `gcp.go`) runs first: they write a kubeconfig from `EKS_CLUSTER_NAME` or `GKE_CLUSTER_NAME` + `GKE_CLUSTER_LOCATION` (and `cloudboot.AWS` can fetch `GEMINI_SECRET_ID`). The image is distroless, so these jobs live in Go, not a shell entrypoint.
- **Claude Code plugin**: `.claude-plugin/` (marketplace + plugin manifest), `agents/k8s-investigator.md` and `skills/investigate-pod` run the CLI from `${CLAUDE_PLUGIN_ROOT}` with `go run`; the plugin is the whole repo, so changing a CLI flag means updating both files.
- **Images**: `Dockerfile` (GKE) and `Dockerfile.aws` (multi-arch, distroless, pinned digest, bundled `kubectl`). Bump both together.
- **No deployment code here.** All Terraform (AWS and GCP) is in the infra repo; this repo only builds the images. `agents-cli deploy` expects the generated `deployment/terraform` layout, which was moved out on purpose, so it needs a manual setup now.

## Rules for this repo

- Tools must stay read-only unless they sit behind the write guard. The CRD tools never print `spec` and refuse `secret*` kinds.
- Before any deploy, run the eval and show the scores. Before any `terraform apply`, show the plan and wait for an explicit yes.
- A change to the container command line, env var names, health path `/list-apps` or ports (8000, 8080) must be mirrored in the infra repo's Terraform.
- Docs are the memory: record decisions as ADRs in `docs/decisions/` (append-only, supersede rather than edit) and update `docs/plans/` when plans change.
- No `Co-Authored-By` or Claude attribution lines in commits (user instruction).
