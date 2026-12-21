---
name: investigate-pod
description: Investigate why a Kubernetes pod is failing (CrashLoopBackOff, OOMKilled, ImagePullBackOff, Pending, evicted, quota, DNS, probe failures) and report ranked root causes with evidence. Use when the user names a pod and namespace or pastes pod logs or events.
allowed-tools: Bash(go run:*), Bash(kubectl get:*), Bash(kubectl describe:*), Bash(kubectl logs:*)
---

Runs the bundled read-only investigator. It needs Go and a working `kubectl` context. It makes no changes to the cluster and calls no LLM.

Live pod (ask for the pod and namespace if missing; add `--context <ctx>` if the user names one):

```bash
cd "${CLAUDE_PLUGIN_ROOT}" && go run ./cmd/k8s-investigator --pod <pod> -n <namespace> --provider none
```

Saved logs or events instead of a cluster: add `--input <logs file or ->` and `--events <events file>`.

Show the report's top root cause, its evidence lines and the suggested fix first, then the other findings. Do not run any kubectl command that changes state. If the command fails because the context or pod is wrong, say so and ask rather than guessing.
