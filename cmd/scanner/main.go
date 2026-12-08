package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Septonious/multidns/core"
)

type targets []string

func (t *targets) String() string     { return strings.Join(*t, " ") }
func (t *targets) Set(s string) error { *t = append(*t, s); return nil }

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	path := flag.String("profile", "profile.json", "server profile")
	auditEvidence := flag.String("audit-evidence", "", "offline administrative evidence JSONL file")
	auditScope := flag.String("audit-scope", "", "managed CIDR scope file for offline audit")
	var ranges targets
	flag.Var(&ranges, "ranges", "IPs, CIDRs or start-end ranges (repeatable)")
	file := flag.String("input", "", "target list file; use - for standard input")
	workers := flag.Int("workers", 4, "concurrent endpoints, 1..4")
	timeout := flag.Int("timeout", 1500, "timeout per transport in milliseconds")
	resume := flag.Uint64("resume-at", 0, "resume from this zero-based result index")
	nsZone := flag.String("ns-zone", "", "also check NS and nameserver A records for this zone")
	verified := flag.Bool("verified-only", false, "output only verified resolvers")
	checks := flag.String("checks", "", "comma-separated checks (default E2E)")
	diagnosticZone := flag.String("diagnostic-zone", "", "controlled zone for optional fixture checks")
	flag.Parse()
	if *auditEvidence != "" || *auditScope != "" {
		if *auditEvidence == "" || *auditScope == "" {
			return fmt.Errorf("audit requires both -audit-evidence and -audit-scope")
		}
		scope, e := os.ReadFile(*auditScope)
		if e != nil {
			return e
		}
		f, e := os.Open(*auditEvidence)
		if e != nil {
			return e
		}
		defer f.Close()
		summary, e := core.AuditResolverEvidence(string(scope), f, os.Stdout)
		if e != nil {
			return e
		}
		b, _ := json.Marshal(summary)
		log.Print(string(b))
		return nil
	}

	b, err := os.ReadFile(*path)
	if err != nil {
		return err
	}
	var p core.Profile
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}

	var selected []string
	if *checks != "" {
		for _, name := range strings.Split(*checks, ",") {
			selected = append(selected, strings.ToUpper(strings.TrimSpace(name)))
		}
	} else if *nsZone != "" {
		selected = []string{"NS", "E2E"}
	}

	var input io.Reader = strings.NewReader(strings.Join(append(ranges, flag.Args()...), "\n") + "\n")
	if *file == "-" {
		input = io.MultiReader(input, os.Stdin)
	} else if *file != "" {
		f, err := os.Open(*file)
		if err != nil {
			return err
		}
		defer f.Close()
		input = io.MultiReader(input, f)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	scanCtx, stop := context.WithCancel(ctx)
	defer stop()
	encoder := json.NewEncoder(os.Stdout)
	var outputErr error
	err = core.ScanTargets(scanCtx, core.ScanOptions{
		Workers: *workers, TimeoutMS: *timeout, Profile: p, ResumeAt: *resume, NSZone: *nsZone, Checks: selected, DiagnosticZone: *diagnosticZone,
	}, input, nil, func(r core.ScanResult) {
		if outputErr != nil || *verified && !r.Tunnel {
			return
		}
		if outputErr = encoder.Encode(r); outputErr != nil {
			stop()
		}
	})
	if outputErr != nil {
		return fmt.Errorf("write results: %w", outputErr)
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}
