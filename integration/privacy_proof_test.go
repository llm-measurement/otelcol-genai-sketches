//go:build integration

// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llm-measurement/otelcol-genai-sketches/internal/privacyproof"
	tracecollectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
)

func TestPrivacyProofOnDeployedConfig(t *testing.T) {
	proofBinary := filepath.Join(t.TempDir(), "privacy-proof")
	build := exec.Command("go", "build", "-o", proofBinary, "./cmd/privacy-proof")
	build.Dir = repoRoot(t)
	build.Env = append(os.Environ(), "GOWORK=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatal("build proof command", err, string(output))
	}
	for _, forward := range []bool{false, true} {
		t.Run(fmt.Sprintf("forward_original_%t", forward), func(t *testing.T) {
			binary := filepath.Join(repoRoot(t), "dist", "otelcol-genai-sketches")
			requireExecutable(t, binary)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			otlp, prom := freePort(t), freePort(t)
			summaries := t.TempDir()
			if err := os.Chmod(summaries, 0700); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			server := grpc.NewServer()
			defer server.Stop()
			sink := &recordingTraceSink{received: make(chan *tracecollectorpb.ExportTraceServiceRequest, 1)}
			tracecollectorpb.RegisterTraceServiceServer(server, sink)
			go func() { _ = server.Serve(listener) }()
			var capturedMu sync.Mutex
			captured := []byte("{}")
			go func() {
				select {
				case req := <-sink.received:
					data, err := privacyproof.MarshalTraceJSON(req)
					if err != nil {
						return
					}
					capturedMu.Lock()
					captured = data
					capturedMu.Unlock()
				case <-ctx.Done():
				}
			}()
			exporter, branch := "", ""
			if forward {
				exporter = fmt.Sprintf("  otlp_grpc/backend:\n    endpoint: %s\n    tls:\n      insecure: true\n", listener.Addr())
				branch = "      exporters: [genaisketch, otlp_grpc/backend]"
			} else {
				branch = "      exporters: [genaisketch]"
			}
			config := fmt.Sprintf(`receivers:
  otlp:
    protocols:
      http:
        endpoint: 127.0.0.1:%d
connectors:
  genaisketch:
    summary_export:
      directory: %s
      producer_id: proof
      scope_id: proof
      key_id: proof
      interval: 1s
exporters:
  prometheus:
    endpoint: 127.0.0.1:%d
    translation_strategy: UnderscoreEscapingWithoutSuffixes
%sservice:
  telemetry:
    metrics:
      level: none
  pipelines:
    traces:
      receivers: [otlp]
%s
    metrics:
      receivers: [genaisketch]
      exporters: [prometheus]
`, otlp, summaries, prom, exporter, branch)
			path := filepath.Join(t.TempDir(), "deployed.yaml")
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			_, logs := startCollector(t, ctx, binary, path)
			waitForOutputEventually(t, logs, regexp.MustCompile(`started genaisketch connector`))
			readback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/logs":
					_, _ = w.Write([]byte(logs.String()))
				case "/traces":
					capturedMu.Lock()
					defer capturedMu.Unlock()
					_, _ = w.Write(captured)
				default:
					w.WriteHeader(404)
				}
			}))
			defer readback.Close()
			plan := privacyproof.Plan{Config: path, OTLPHTTP: privacyproof.Target{URL: fmt.Sprintf("http://127.0.0.1:%d/v1/traces", otlp)}, QuietWindow: true, Surfaces: map[string]privacyproof.Target{
				"metrics/prometheus": {URL: fmt.Sprintf("http://127.0.0.1:%d/metrics", prom)}, "logs/genaisketch": {URL: readback.URL + "/logs"}, "summaries/genaisketch": {Directory: summaries},
			}}
			if forward {
				plan.Surfaces["traces/otlp_grpc/backend"] = privacyproof.Target{URL: readback.URL + "/traces"}
			}
			plan.Config = filepath.Base(path)
			planPath := filepath.Join(filepath.Dir(path), "plan.json")
			planData, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(planPath, planData, 0600); err != nil {
				t.Fatal(err)
			}
			command := exec.CommandContext(ctx, proofBinary, "--plan", planPath, "--wait", "15s", "--json")
			command.Dir = t.TempDir()
			var stdout, diagnostic bytes.Buffer
			command.Stdout = &stdout
			command.Stderr = &diagnostic
			err = command.Run()
			var report privacyproof.Report
			if decodeErr := json.Unmarshal(stdout.Bytes(), &report); decodeErr != nil {
				t.Fatal("CLI did not print a receipt", decodeErr, diagnostic.String())
			}
			if forward {
				if err == nil || report.Passed {
					t.Fatal("unredacted forward passed", report)
				}
				found := false
				for _, result := range report.Surfaces {
					if strings.HasPrefix(result.Surface, "traces/") && result.Status == "FAIL" && strings.Contains(result.Reason, "canary") {
						found = true
					}
				}
				if !found {
					t.Fatalf("forwarded canary not diagnosed: %+v %v", report, err)
				}
				t.Log("forwarded original: FAIL on canaries (required negative control)")
			} else {
				if err != nil || !report.Passed {
					t.Fatalf("native proof failed: %+v %v\n%s", report, err, logs.String())
				}
				t.Log("native collector metrics, top-k logs and summary payloads: PASS")
			}
			data, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{"FAKE_USER_", "FAKE_SESSION_", "FAKE_PROMPT_", "@example.invalid", "FAKE_TOKEN_"} {
				if bytes.Contains(data, []byte(private)) {
					t.Fatal("receipt disclosed canary data")
				}
			}
		})
	}
}
