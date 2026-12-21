---
name: investigate-pod
description: Investigate why a Kubernetes pod is failing (CrashLoopBackOff, OOMKilled, ImagePullBackOff, Pending, evicted, quota, DNS, probe failures) and report ranked root causes with evidence. Use when the user names a pod and namespace or pastes pod logs or events.
allowed-tools: Bash(go run:*), Bash(kubectl get:*), Bash(kubectl describe:*), Bash(kubectl logs:*)
---

Runs the bundled read-only investigator. It needs Go and a working `kubectl` context. It makes no changes to the cluster and calls no LLM.

Live pod (ask for the pod and namespace if missing; add `--context <ctx>` if the user names one):

```bash
cd "${CLAUDE_PLUGIN_ROOT}" && go run ./cmd/k8s-investigator --pod <pod> -n <namespace> --provider none --html-out "${TMPDIR:-/tmp}/k8s-report-<pod>.html"
```

Saved logs or events instead of a cluster: add `--input <logs file or ->` and `--events <events file>`.

The command prints a Markdown report and also writes an HTML copy. Do not paste the Markdown. Reply with a short readable summary: severity and confidence, the top root cause in one or two sentences, two or three key evidence lines, the fix as numbered steps, and one line for any other findings. End with the full path of the HTML report so the user can open it. Only run read-only `kubectl get`, `describe` and `logs`. If the command fails because the context or pod is wrong, say so and ask rather than guessing.
