package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/hardikshah/k8s-incidents-agent/internal/investigator"
	"github.com/hardikshah/k8s-incidents-agent/internal/llm"
	"github.com/hardikshah/k8s-incidents-agent/internal/logs"
	"github.com/hardikshah/k8s-incidents-agent/internal/model"
	"github.com/hardikshah/k8s-incidents-agent/internal/report"
	"github.com/hardikshah/k8s-incidents-agent/internal/tools"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	return runWithRegistry(args, stdin, stdout, nil)
}

func runWithRegistry(args []string, stdin io.Reader, stdout io.Writer, registry *tools.Registry) error {
	fs := flag.NewFlagSet("k8s-investigator", flag.ContinueOnError)
	var (
		inputPath   string
		eventsPath  string
		namespace   string
		pod         string
		container   string
		deployment  string
		node        string
		previous    bool
		tailLines   int
		since       string
		kubeconfig  string
		kubeContext string
		format      string
		outPath     string
		htmlOutPath string
		provider    string
		llmModel    string
		maxEvidence int
	)

	fs.StringVar(&pod, "pod", "", "Pod name to investigate using the get_pod_logs tool")
	fs.StringVar(&pod, "p", "", "Shorthand for --pod")
	fs.StringVar(&namespace, "namespace", "", "Kubernetes namespace of the pod")
	fs.StringVar(&namespace, "n", "", "Shorthand for --namespace")
	fs.StringVar(&container, "container", "", "Optional container name inside the pod")
	fs.StringVar(&container, "c", "", "Shorthand for --container")
	fs.StringVar(&deployment, "deployment", "", "Optional Deployment name for rollout history (auto-resolved from pod if omitted)")
	fs.StringVar(&deployment, "d", "", "Shorthand for --deployment")
	fs.StringVar(&node, "node", "", "Optional Kubernetes node name for node diagnostics")
	fs.BoolVar(&previous, "previous", false, "Fetch logs from the previous terminated container instance")
	fs.IntVar(&tailLines, "tail", 500, "Number of recent log lines to fetch via get_pod_logs")
	fs.StringVar(&since, "since", "", "Only fetch logs newer than a relative duration (e.g. 15m, 1h)")
	fs.StringVar(&kubeconfig, "kubeconfig", "", "Optional path to kubeconfig file")
	fs.StringVar(&kubeContext, "context", "", "Optional kubeconfig context name")
	fs.StringVar(&inputPath, "input", "", "Optional log file path (or '-' for stdin) instead of live get_pod_logs")
	fs.StringVar(&inputPath, "i", "", "Shorthand for --input")
	fs.StringVar(&eventsPath, "events", "", "Optional path to Kubernetes events or 'kubectl describe' output")
	fs.StringVar(&format, "format", "markdown", "Output format: markdown, html, or json")
	fs.StringVar(&outPath, "out", "", "Optional file path to write the primary report (defaults to stdout)")
	fs.StringVar(&outPath, "o", "", "Shorthand for --out")
	fs.StringVar(&htmlOutPath, "html-out", "", "Optional file path to also write a standalone HTML report")
	fs.StringVar(&provider, "provider", "auto", "Optional LLM enricher: auto, none, gemini, openai")
	fs.StringVar(&llmModel, "model", "", "Optional LLM model override")
	fs.IntVar(&maxEvidence, "max-evidence", 5, "Maximum supporting evidence lines captured per finding")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if pod == "" && inputPath == "" && fs.NArg() > 0 {
		pod = fs.Arg(0)
	}

	if registry == nil {
		if fixturesDir := strings.TrimSpace(os.Getenv("K8S_FIXTURES_DIR")); fixturesDir != "" {
			registry = tools.NewFixtureRegistry(fixturesDir)
		} else {
			registry = tools.NewDefaultRegistry()
		}
	}

	var enricher investigator.Enricher
	client, err := llm.NewClient(llm.Provider(strings.ToLower(provider)), llmModel)
	if err != nil {
		return err
	}
	if client != nil {
		enricher = client
	}

	agent := investigator.NewAgent(investigator.Options{
		Target: model.TargetContext{
			Namespace:  namespace,
			Pod:        pod,
			Container:  container,
			Deployment: deployment,
			Node:       node,
		},
		MaxEvidence: maxEvidence,
		Enricher:    enricher,
		Tools:       registry,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var invReport model.InvestigationReport
	if pod != "" && inputPath == "" {
		invReport, err = agent.InvestigatePod(ctx, tools.GetPodLogsInput{
			Pod:        pod,
			Namespace:  namespace,
			Container:  container,
			Previous:   previous,
			TailLines:  tailLines,
			Since:      since,
			Timestamps: true,
			Kubeconfig: kubeconfig,
			Context:    kubeContext,
		})
		if err != nil {
			return err
		}
	} else {
		entries, summary, sourceLabel, err := loadAllLogs(inputPath, eventsPath, stdin)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			return fmt.Errorf("no log lines found; provide --pod <pod> (uses get_pod_logs) or --input <file>")
		}
		agent = investigator.NewAgent(investigator.Options{
			Target: model.TargetContext{
				Namespace: namespace,
				Pod:       pod,
				Container: container,
				Source:    sourceLabel,
			},
			MaxEvidence: maxEvidence,
			Enricher:    enricher,
			Tools:       registry,
		})
		invReport = agent.Investigate(ctx, entries, summary)
	}

	rendered, err := report.Format(invReport, format)
	if err != nil {
		return err
	}

	if htmlOutPath != "" {
		htmlRendered, err := report.Format(invReport, "html")
		if err != nil {
			return err
		}
		if err := report.WriteFile(htmlOutPath, htmlRendered); err != nil {
			return fmt.Errorf("write html report %s: %w", htmlOutPath, err)
		}
	}

	if outPath != "" {
		if err := report.WriteFile(outPath, rendered); err != nil {
			return fmt.Errorf("write report %s: %w", outPath, err)
		}
		return nil
	}

	_, err = io.WriteString(stdout, rendered)
	return err
}

func loadAllLogs(inputPath, eventsPath string, stdin io.Reader) ([]model.LogEntry, model.LogSummary, string, error) {
	var allEntries []model.LogEntry
	var combined model.LogSummary
	var sources []string

	primaryReader, primarySource, closePrimary, err := openInput(inputPath, stdin)
	if err != nil {
		return nil, combined, "", err
	}
	defer closePrimary()

	entries, summary, err := logs.Parse(primaryReader, primarySource)
	if err != nil {
		return nil, combined, "", err
	}
	allEntries = append(allEntries, entries...)
	combined.Merge(summary)
	sources = append(sources, primarySource)

	if eventsPath != "" {
		f, err := os.Open(eventsPath)
		if err != nil {
			return nil, combined, "", fmt.Errorf("open events file %s: %w", eventsPath, err)
		}
		defer f.Close()

		evEntries, evSummary, err := logs.Parse(f, eventsPath)
		if err != nil {
			return nil, combined, "", err
		}
		offset := len(allEntries)
		for i := range evEntries {
			evEntries[i].LineNumber += offset
		}
		allEntries = append(allEntries, evEntries...)
		combined.Merge(evSummary)
		sources = append(sources, eventsPath)
	}

	sourceLabel := strings.Join(sources, ", ")
	combined.EventSource = sourceLabel
	return allEntries, combined, sourceLabel, nil
}

func openInput(inputPath string, stdin io.Reader) (io.Reader, string, func(), error) {
	if inputPath == "" || inputPath == "-" {
		if inputPath == "" {
			if f, ok := stdin.(*os.File); ok {
				info, err := f.Stat()
				if err == nil && (info.Mode()&os.ModeCharDevice) != 0 {
					return nil, "", func() {}, fmt.Errorf("no input file provided and stdin is a terminal; pass --input <file> or pipe logs")
				}
			}
		}
		return stdin, "stdin", func() {}, nil
	}

	f, err := os.Open(inputPath)
	if err != nil {
		return nil, "", func() {}, fmt.Errorf("open input %s: %w", inputPath, err)
	}
	return f, inputPath, func() { _ = f.Close() }, nil
}
