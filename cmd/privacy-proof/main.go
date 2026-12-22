// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/llm-measurement/otelcol-genai-sketches/internal/privacyproof"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, diagnostic io.Writer) int {
	flags := flag.NewFlagSet("privacy-proof", flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	planPath := flags.String("plan", "", "private JSON plan for the deployed config, ingress and every output")
	wait := flags.Duration("wait", 90*time.Second, "maximum time to wait for fresh exports (1s to 5m)")
	jsonOutput := flags.Bool("json", false, "print the content-free evidence receipt as JSON")
	if flags.Parse(args) != nil {
		return 2
	}
	if *planPath == "" || flags.NArg() != 0 {
		fmt.Fprintln(diagnostic, "usage: privacy-proof --plan plan.json [--wait 90s] [--json]")
		return 2
	}
	plan, err := loadPlan(*planPath)
	if err != nil {
		fmt.Fprintln(diagnostic, "FAIL plan:", err)
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	report, err := privacyproof.Run(ctx, plan, *wait)
	if writeReport(out, report, *jsonOutput) != nil {
		fmt.Fprintln(diagnostic, "FAIL receipt: cannot write output")
		return 1
	}
	if err != nil {
		fmt.Fprintln(diagnostic, "FAIL privacy-proof:", err)
		return 1
	}
	if _, err := fmt.Fprintln(diagnostic, "PASS privacy-proof: all configured surfaces observed and scanned"); err != nil {
		return 1
	}
	return 0
}

func loadPlan(path string) (privacyproof.Plan, error) {
	var plan privacyproof.Plan
	data, err := privacyproof.ReadFile(path, 1<<20)
	if err != nil {
		return plan, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&plan) != nil || decoder.Decode(new(any)) != io.EOF {
		return plan, errors.New("expected one JSON plan with known fields")
	}
	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return plan, errors.New("cannot resolve plan directory")
	}
	resolve := func(path string) string {
		if path == "" || filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(base, path)
	}
	plan.Config = resolve(plan.Config)
	plan.OTLPHTTP.HeadersFile = resolve(plan.OTLPHTTP.HeadersFile)
	plan.OTLPGRPC.HeadersFile = resolve(plan.OTLPGRPC.HeadersFile)
	plan.OTLPGRPC.CAFile = resolve(plan.OTLPGRPC.CAFile)
	plan.OTLPGRPC.CertificateFile = resolve(plan.OTLPGRPC.CertificateFile)
	plan.OTLPGRPC.KeyFile = resolve(plan.OTLPGRPC.KeyFile)
	for id, target := range plan.Surfaces {
		target.File = resolve(target.File)
		target.Directory = resolve(target.Directory)
		target.HeadersFile = resolve(target.HeadersFile)
		plan.Surfaces[id] = target
	}
	return plan, nil
}

func writeReport(out io.Writer, report privacyproof.Report, jsonOutput bool) error {
	if jsonOutput {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	} else {
		if _, err := fmt.Fprintln(out, "Config SHA256:", report.ConfigSHA256); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, "Probe trace ID:", report.TraceID); err != nil {
			return err
		}
		for _, surface := range report.Surfaces {
			if _, err := fmt.Fprintf(out, "%s %q: %s\n", surface.Status, surface.Surface, surface.Reason); err != nil {
				return err
			}
		}
	}
	return nil
}
