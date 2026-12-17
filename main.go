package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Sukhendu2002/debrief/engine"
)

const usage = `Usage:
  debrief [options]
  debrief trace <session> [options]
  debrief note <command> <session> [options]

Examples:
  debrief --days 3
  debrief --raw --tool claude
  debrief trace --latest
  debrief note list session.jsonl

Daily brief options:
`

func main() {
	var (
		days       = flag.Int("days", 1, "how many days back to scan")
		sinceFlag  = flag.String("since", "", "absolute date YYYY-MM-DD (overrides --days)")
		toolFlag   = flag.String("tool", "all", "session source: claude | codex | pi | gemini | both (claude+codex) | all")
		inferFlag  = flag.String("inference", "auto", "inference CLI: claude | codex | pi | gemini | auto | /path/to/cli")
		sources    = flag.Bool("sources", false, "print each session source's directory and session counts as JSON, then exit")
		rawFlag    = flag.Bool("raw", false, "skip inference; print scored candidates as JSON")
		minScore   = flag.Int("min-score", 2, "minimum candidate score to keep")
		topN       = flag.Int("top", 30, "max candidates to send to inference (0 = all)")
		archiveDir = flag.String("archive-dir", filepath.Join(os.Getenv("HOME"), ".claude", "debrief"), "where to write the dated markdown archive")
		noArchive  = flag.Bool("no-archive", false, "do not write the archive file")
		timeoutSec = flag.Int("timeout", 240, "inference timeout in seconds")
	)
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), usage)
		flag.PrintDefaults()
	}
	if args := os.Args[1:]; len(args) > 0 {
		switch args[0] {
		case "help", "-h", "--h", "-help", "--help":
			flag.CommandLine.SetOutput(os.Stdout)
			flag.Usage()
			return
		case "note":
			if err := runNote(args[1:], os.Stdout, os.Stderr); err != nil {
				fmt.Fprintf(os.Stderr, "debrief: %v\n", err)
				os.Exit(noteExitCode(err))
			}
			return
		case "trace":
			if err := runTrace(args[1:], os.Stdout, os.Stderr); err != nil {
				die("%v", err)
			}
			return
		}
	}
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "debrief: unknown argument %q (see debrief --help)\n", flag.Arg(0))
		os.Exit(2)
	}

	var since time.Time
	if *sinceFlag != "" {
		t, err := time.ParseInLocation("2006-01-02", *sinceFlag, time.Local)
		if err != nil {
			die("bad --since: %v", err)
		}
		since = t
	}

	opts := engine.Options{
		Days:     *days,
		Since:    since,
		Tool:     *toolFlag,
		MinScore: *minScore,
		Top:      *topN,
	}

	if *sources {
		found, err := engine.DetectSources(opts)
		if err != nil {
			die("%v", err)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(found)
		return
	}

	res, err := engine.Collect(opts)
	if err != nil {
		die("%v", err)
	}
	tools := res.Tools

	for _, w := range res.Warnings {
		fmt.Fprintf(os.Stderr, "warn: %s scan failed: %v\n", w.Tool, w.Err)
	}

	fmt.Fprintf(os.Stderr, "scanned %d sessions across %s, %d total pairs, %d candidates after scoring\n",
		res.Sessions, strings.Join(tools, "+"), res.Pairs, len(res.Candidates))

	if *rawFlag {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return
	}

	if len(res.Candidates) == 0 {
		fmt.Fprintln(os.Stderr, "no candidates — nothing to debrief")
		return
	}

	cli, err := detectInferenceCLI(*inferFlag)
	if err != nil {
		die("%v", err)
	}
	fmt.Fprintf(os.Stderr, "inference: %s (timeout %ds)\n", cli, *timeoutSec)

	prompt := buildPrompt(res.Candidates)
	// SIGTERM/SIGINT cancel the run, and runInference kills the inference
	// CLI's whole process group on the way out so nothing is orphaned.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	out, err := runInference(ctx, cli, prompt, time.Duration(*timeoutSec)*time.Second)
	if err != nil {
		die("inference: %v", err)
	}

	fmt.Println(out)

	if !*noArchive {
		if err := archive(*archiveDir, res.Since, tools, res.Sessions, res.Pairs, len(res.Candidates), cli, out); err != nil {
			fmt.Fprintf(os.Stderr, "warn: archive failed: %v\n", err)
		}
	}
}

func buildPrompt(candidates []engine.Candidate) string {
	body, _ := json.MarshalIndent(candidates, "", "  ")
	var sb strings.Builder
	sb.WriteString(systemPrompt)
	sb.WriteString("\n\n--- CANDIDATES ---\n")
	sb.Write(body)
	sb.WriteString("\n--- END CANDIDATES ---\n")
	return sb.String()
}

func archive(dir string, since time.Time, tools []string, sessions, pairs, candidates int, cli, body string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	name := fmt.Sprintf("debrief-%s.md", time.Now().Format("2006-01-02"))
	path := filepath.Join(dir, name)
	header := fmt.Sprintf("# Debrief %s\n\n_window: since %s | tools: %s | sessions: %d | pairs: %d | candidates: %d | inference: %s_\n\n",
		time.Now().Format("2006-01-02 15:04"),
		since.Format("2006-01-02"),
		strings.Join(tools, "+"),
		sessions, pairs, candidates, cli,
	)
	return os.WriteFile(path, []byte(header+body+"\n"), 0o644)
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "debrief: "+format+"\n", a...)
	os.Exit(1)
}
