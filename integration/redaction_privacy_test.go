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
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/frequentitems"
	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/summary"
	"github.com/llm-measurement/otelcol-genai-sketches/internal/privacyproof"
	tracecollectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

func TestRedactionPrivacyProofRun(t *testing.T) {
	fixture := startRedactionPipeline(t, true)
	var traceMu sync.Mutex
	traceJSON := []byte("{}")
	readback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/logs":
			_, _ = w.Write([]byte(fixture.output.String()))
		case "/traces":
			traceMu.Lock()
			defer traceMu.Unlock()
			select {
			case request := <-fixture.received:
				data, err := privacyproof.MarshalTraceJSON(request)
				if err != nil {
					http.Error(w, "cannot encode forwarded OTLPJSON", http.StatusInternalServerError)
					return
				}
				traceJSON = data
			default:
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(traceJSON)
		default:
			http.NotFound(w, r)
		}
	}))
	defer readback.Close()
	plan := privacyproof.Plan{
		Config:      fixture.configPath,
		OTLPGRPC:    privacyproof.GRPCTarget{Endpoint: fmt.Sprintf("127.0.0.1:%d", fixture.otlp), Insecure: true},
		QuietWindow: true,
		Surfaces: map[string]privacyproof.Target{
			"metrics/prometheus":        {URL: fmt.Sprintf("http://127.0.0.1:%d/metrics", fixture.prom)},
			"logs/genaisketch":          {URL: readback.URL + "/logs"},
			"summaries/genaisketch":     {Directory: fixture.summaryDir},
			"traces/otlp_grpc/existing": {URL: readback.URL + "/traces"},
		},
	}
	wait := 20 * time.Second
	if os.Getenv("GENAI_TEST_IMAGE") != "" {
		wait = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	report, err := privacyproof.Run(ctx, plan, 15*time.Second)
	if err != nil || !report.Passed {
		t.Fatalf("complete redaction proof failed: %+v (%v)\n%s", report, err, fixture.output.String())
	}
	seen := map[string]bool{}
	for _, result := range report.Surfaces {
		if _, ok := plan.Surfaces[result.Surface]; !ok || seen[result.Surface] ||
			result.Status != "PASS" || result.Bytes == 0 || len(result.SHA256) != 64 {
			t.Fatalf("expected four distinct fresh PASS surfaces: %+v", report)
		}
		seen[result.Surface] = true
		t.Logf("%s: %s (%s)", result.Surface, result.Status, result.Reason)
	}
	if len(seen) != 4 {
		t.Fatalf("checked %d surfaces, want all four", len(seen))
	}
	traceMu.Lock()
	forwarded := bytes.Clone(traceJSON)
	traceMu.Unlock()
	if len(report.TraceID) != 32 || !bytes.Contains(forwarded, []byte(report.TraceID)) {
		t.Fatal("forwarded OTLPJSON did not retain the probe's hex trace ID")
	}
	for _, canary := range []string{"FAKE_USER_", "FAKE_SESSION_", "FAKE_PROMPT_", "@example.invalid", "FAKE_TOKEN_"} {
		if bytes.Contains(forwarded, []byte(canary)) {
			t.Fatal("redacted forwarded copy retained canary data")
		}
	}
	t.Log("complete privacyproof.Run WITH recipe: PASS on four fresh real-binary surfaces")
	if os.Getenv("GENAI_TEST_IMAGE") != "" {
		runImagePrivacyCommand(t, ctx, plan)
	}
}

func runImagePrivacyCommand(t *testing.T, ctx context.Context, plan privacyproof.Plan) {
	t.Helper()
	planPath := filepath.Join(t.TempDir(), "privacy-plan.json")
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, "make", "privacy-proof", "PRIVACY_ARGS=--plan='"+planPath+"' --wait=15s")
	command.Dir = repoRoot(t)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("make privacy-proof against production image: %v\n%s", err, output)
	} else {
		t.Logf("make privacy-proof against production image:\n%s", output)
	}
}

func TestRedactionPrivacyFanout(t *testing.T) {
	probe, err := privacyproof.NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	request := probe.Request()
	spans := &request.ResourceSpans[0].ScopeSpans[0].Spans
	for i := 0; i < 2; i++ {
		span := proto.Clone((*spans)[0]).(*tracepb.Span)
		span.SpanId = bytes.Repeat([]byte{byte(i + 10)}, 8)
		span.Attributes = withoutUsageAttributes(span.Attributes)
		if i == 0 {
			span.Attributes = append(span.Attributes,
				intKV("gen_ai.usage.prompt_tokens", 5), intKV("gen_ai.usage.completion_tokens", 3))
		}
		*spans = append(*spans, span)
	}
	var baseline redactionResult
	for _, redact := range []bool{false, true} {
		name := "without_redaction"
		if redact {
			name = "with_recipe"
		}
		t.Run(name, func(t *testing.T) {
			result := runRedactionPipeline(t, request, redact)
			encoded := marshalForwarded(t, result.forwarded)
			if redact {
				if err := privacyproof.Scan(encoded, probe.Values()); err != nil {
					t.Fatalf("forwarded copy: scanner must PASS: %v", err)
				}
				assertRedactedCopy(t, request, result.forwarded, result.allowedKeys)
				t.Log("WITH recipe: forwarded copy scanner PASS")
			} else {
				for _, value := range probe.Values() {
					if !bytes.Contains(encoded, []byte(value)) {
						t.Fatal("negative control canary is not visible in forwarded OTLPJSON")
					}
					if privacyproof.Scan(encoded, []string{value}) == nil {
						t.Fatal("negative control did not visibly forward every canary")
					}
				}
				want := proto.Clone(request).(*tracecollectorpb.ExportTraceServiceRequest)
				normalizeEmptyTraceFields(want)
				normalizeEmptyTraceFields(result.forwarded)
				if !proto.Equal(want, result.forwarded) {
					t.Fatal("unredacted forwarding changed the original request")
				}
				t.Log("WITHOUT redaction: all five canaries visibly forwarded; scanner FAIL as required")
			}
			assertPrivateRedactionSurfaces(t, result, probe.Values())
			for counter, want := range map[string]uint64{
				"requests": 3, "input_tokens": 16, "output_tokens": 10, "missing_token_usage": 1,
			} {
				if got := result.document.Counters[counter]; got != want {
					t.Fatalf("%s=%d, want %d", counter, got, want)
				}
				labels := map[string]string{"slice": "by_model", "slice_value": "gen_ai.request.model=" + probe.Model}
				got, ok := metricValue(t, result.metrics, "gen_ai_sketch_"+counter+"_total", labels)
				if !ok || got != float64(want) {
					t.Fatalf("metric %s=%v (present=%v), want %d", counter, got, ok, want)
				}
			}
			for sketch, weight := range map[string]int64{"top_users": 26, "top_prompts": 26, "top_sessions_requests": 3} {
				items, err := frequentitems.Parse(result.document.Sketches[sketch].Data)
				if err != nil || items.TotalWeight() != weight {
					t.Fatalf("%s lost original keyed inputs (want weight %d): %v", sketch, weight, err)
				}
			}
			if !redact {
				baseline = result
				return
			}
			if !reflect.DeepEqual(baseline.document.Counters, result.document.Counters) ||
				!reflect.DeepEqual(baseline.document.Sketches, result.document.Sketches) ||
				baseline.document.AccountingID != result.document.AccountingID {
				t.Fatal("backend redaction changed original accounting or serialized sketches")
			}
			if !reflect.DeepEqual(redactionMetricValues(t, baseline.metrics), redactionMetricValues(t, result.metrics)) {
				t.Fatal("backend redaction changed original connector metrics")
			}
			t.Log("original metrics, accounting ID, counters and serialized sketches unchanged")
		})
	}
}

func TestRedactionAttributeCoverage(t *testing.T) {
	probe, err := privacyproof.NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	request := probe.Request()
	rs := request.ResourceSpans[0]
	scope := rs.ScopeSpans[0]
	span := scope.Spans[0]
	span.Attributes = append(span.Attributes, stringKV("redaction.redacted.keys", probe.Values()[0]), stringKV("redaction.allowed.keys", probe.Values()[3]))
	for i, value := range probe.Values() {
		// Include container-valued attributes under disallowed keys as well as strings.
		attrs := []*commonpb.KeyValue{stringKV(fmt.Sprintf("private.value.%d", i), value), {
			Key: fmt.Sprintf("private.map.%d", i), Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{
				KvlistValue: &commonpb.KeyValueList{Values: []*commonpb.KeyValue{stringKV("nested", value)}},
			}},
		}}
		rs.Resource.Attributes = append(rs.Resource.Attributes, attrs...)
		scope.Scope.Attributes = append(scope.Scope.Attributes, attrs...)
		span.Events = append(span.Events, &tracepb.Span_Event{Name: "safe-event", Attributes: attrs})
	}
	result := runRedactionPipeline(t, request, true)
	if err := privacyproof.Scan(marshalForwarded(t, result.forwarded), probe.Values()); err != nil {
		t.Fatalf("resource/scope/event attribute filtering: %v", err)
	}
	assertRedactedCopy(t, request, result.forwarded, result.allowedKeys)
	assertPrivateRedactionSurfaces(t, result, probe.Values())
}

// These read-only negative tests preserve the upstream processor's actual boundary.
func TestRedactionKnownLimits(t *testing.T) {
	for _, field := range []string{
		"span_name", "event_name", "status_message", "link_attributes", "trace_state",
		"scope_name", "scope_version", "resource_schema_url", "scope_schema_url", "allowed_value",
	} {
		t.Run(field, func(t *testing.T) {
			probe, err := privacyproof.NewProbe()
			if err != nil {
				t.Fatal(err)
			}
			request := probe.Request()
			rs := request.ResourceSpans[0]
			scope := rs.ScopeSpans[0]
			span := scope.Spans[0]
			value := probe.Values()[0]
			switch field {
			case "span_name":
				span.Name = value
			case "event_name":
				span.Events = []*tracepb.Span_Event{{Name: value}}
			case "status_message":
				span.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: value}
			case "link_attributes":
				span.Links = []*tracepb.Span_Link{{TraceId: probe.TraceID, SpanId: span.SpanId, Attributes: []*commonpb.KeyValue{stringKV("user.id", value)}}}
			case "trace_state":
				span.TraceState = "private=" + value
			case "scope_name":
				scope.Scope.Name = value
			case "scope_version":
				scope.Scope.Version = value
			case "resource_schema_url":
				rs.SchemaUrl = "https://example.invalid/" + value
			case "scope_schema_url":
				scope.SchemaUrl = "https://example.invalid/" + value
			case "allowed_value":
				rs.Resource.Attributes = []*commonpb.KeyValue{stringKV("service.name", value)}
			}
			result := runRedactionPipeline(t, request, true)
			assertRedactedCopy(t, request, result.forwarded, result.allowedKeys)
			if privacyproof.Scan(marshalForwarded(t, result.forwarded), []string{value}) == nil {
				t.Fatalf("expected scanner FAIL for unsupported field %s", field)
			}
			t.Logf("known limit %s: scanner FAIL as required", field)
		})
	}
}

type redactionResult struct {
	forwarded   *tracecollectorpb.ExportTraceServiceRequest
	metrics     string
	logs        string
	document    summary.Envelope
	allowedKeys map[string]bool
}

type redactionFixture struct {
	configPath, summaryDir string
	otlp, prom             int
	output                 *collectorOutput
	received               <-chan *tracecollectorpb.ExportTraceServiceRequest
	allowedKeys            map[string]bool
}

func startRedactionPipeline(t *testing.T, redact bool) redactionFixture {
	t.Helper()
	binary := filepath.Join(repoRoot(t), "dist", "otelcol-genai-sketches")
	image := os.Getenv("GENAI_TEST_IMAGE")
	if image == "" {
		requireExecutable(t, binary)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	sink := &recordingTraceSink{received: make(chan *tracecollectorpb.ExportTraceServiceRequest, 10)}
	tracecollectorpb.RegisterTraceServiceServer(server, sink)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	data, err := os.ReadFile(filepath.Join(repoRoot(t), "examples/shadow-mode/redaction/collector-grpc.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := yaml.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	otlp, prom := freePort(t), freePort(t)
	protocols := config["receivers"].(map[string]any)["otlp"].(map[string]any)["protocols"].(map[string]any)
	delete(protocols, "http")
	protocols["grpc"].(map[string]any)["endpoint"] = fmt.Sprintf("127.0.0.1:%d", otlp)
	exporters := config["exporters"].(map[string]any)
	exporter := exporters["otlp_grpc/existing"].(map[string]any)
	exporter["endpoint"] = listener.Addr().String()
	exporter["tls"] = map[string]any{"insecure": true}
	exporters["prometheus"].(map[string]any)["endpoint"] = fmt.Sprintf("127.0.0.1:%d", prom)
	processors := config["processors"].(map[string]any)
	allowed := map[string]bool{}
	for _, key := range processors["redaction/existing"].(map[string]any)["allowed_keys"].([]any) {
		allowed[key.(string)] = true
	}
	for _, name := range []string{"batch/sketches", "batch/existing"} {
		processors[name].(map[string]any)["timeout"] = "10ms"
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	connector := config["connectors"].(map[string]any)
	connector["genaisketch"] = map[string]any{
		"window_duration": "24h",
		"topk_keys":       []any{map[string]any{"field": "prompt_key"}, map[string]any{"field": "user_key"}, map[string]any{"field": "session_key", "weight": "requests"}},
		"summary_export":  map[string]any{"directory": dir, "producer_id": "redaction-proof", "scope_id": "redaction-proof", "key_id": "synthetic", "interval": "1s"},
	}
	service := config["service"].(map[string]any)
	service["telemetry"] = map[string]any{"metrics": map[string]any{"level": "none"}}
	if !redact {
		delete(processors, "redaction/existing")
		service["pipelines"].(map[string]any)["traces/existing"].(map[string]any)["processors"] = []string{"batch/existing"}
	}
	data, err = yaml.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "collector.yaml")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var output *collectorOutput
	if image == "" {
		_, output = startCollector(t, ctx, binary, path)
	} else {
		output = startRedactionContainer(t, ctx, image, path, dir, otlp)
	}
	waitForOutputEventually(t, output, regexp.MustCompile(`started genaisketch connector`))
	return redactionFixture{configPath: path, summaryDir: dir, otlp: otlp, prom: prom,
		output: output, received: sink.received, allowedKeys: allowed}
}

func startRedactionContainer(t *testing.T, ctx context.Context, image, config, dir string, port int) *collectorOutput {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Fatal("production-image redaction proof requires Linux host networking; use the Linux CI job")
	}
	name := fmt.Sprintf("genai-redaction-%d-%d", os.Getpid(), port)
	args := []string{"run", "--rm", "--pull=never", "--name", name,
		"--network=host", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges:true",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--env", "GENAI_SKETCH_SECRET",
		"--mount", fmt.Sprintf("type=bind,src=%s,dst=%s,readonly", config, config),
		"--mount", fmt.Sprintf("type=bind,src=%s,dst=%s", dir, dir)}
	if platform := os.Getenv("GENAI_TEST_PLATFORM"); platform != "" {
		args = append(args, "--platform", platform)
	}
	args = append(args, image, "--config", config)
	_, logs := startCollectorCommand(t, exec.CommandContext(ctx, "docker", args...))
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if output, err := exec.CommandContext(cleanup, "docker", "rm", "--force", name).CombinedOutput(); err != nil {
			t.Logf("container cleanup: %s (%v)", output, err)
		}
	})
	return logs
}

func runRedactionPipeline(t *testing.T, request *tracecollectorpb.ExportTraceServiceRequest, redact bool) redactionResult {
	t.Helper()
	fixture := startRedactionPipeline(t, redact)
	sendTraceRequestEventually(t, fixture.otlp, request)
	var forwarded *tracecollectorpb.ExportTraceServiceRequest
	select {
	case forwarded = <-fixture.received:
	case <-time.After(15 * time.Second):
		t.Fatalf("backend received no trace: %s", fixture.output.String())
	}
	var count uint64
	for _, rs := range request.ResourceSpans {
		for _, scope := range rs.ScopeSpans {
			count += uint64(len(scope.Spans))
		}
	}
	document := waitSummary(t, fixture.summaryDir, count)
	metrics := scrapeEventually(t, fixture.prom, regexp.MustCompile(`gen_ai_sketch_requests_total`))
	logs := waitForOutputEventually(t, fixture.output, regexp.MustCompile(`genaisketch topk snapshot`))
	return redactionResult{forwarded: forwarded, metrics: metrics, logs: logs, document: document, allowedKeys: fixture.allowedKeys}
}

func assertPrivateRedactionSurfaces(t *testing.T, result redactionResult, values []string) {
	t.Helper()
	encoded, err := result.document.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	// Keep the summary envelope so payload kinds select the correct binary parsers.
	for name, data := range map[string][]byte{"metrics": []byte(result.metrics), "logs": []byte(result.logs), "summary": encoded} {
		if err := privacyproof.Scan(data, values); err != nil {
			t.Fatalf("%s scanner must PASS: %v", name, err)
		}
	}
}

func marshalForwarded(t *testing.T, request *tracecollectorpb.ExportTraceServiceRequest) []byte {
	t.Helper()
	data, err := privacyproof.MarshalTraceJSON(request)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func assertRedactedCopy(t *testing.T, original, forwarded *tracecollectorpb.ExportTraceServiceRequest, allowed map[string]bool) {
	t.Helper()
	want := proto.Clone(original).(*tracecollectorpb.ExportTraceServiceRequest)
	filter := func(attrs []*commonpb.KeyValue) []*commonpb.KeyValue {
		var kept []*commonpb.KeyValue
		for _, attr := range attrs {
			if allowed[attr.Key] {
				kept = append(kept, attr)
			}
		}
		return kept
	}
	for _, rs := range want.ResourceSpans {
		rs.Resource.Attributes = filter(rs.Resource.Attributes)
		for _, scope := range rs.ScopeSpans {
			scope.Scope.Attributes = filter(scope.Scope.Attributes)
			for _, span := range scope.Spans {
				span.Attributes = filter(span.Attributes)
				for _, event := range span.Events {
					event.Attributes = filter(event.Attributes)
				}
			}
		}
	}
	normalizeEmptyTraceFields(want)
	normalizeEmptyTraceFields(forwarded)
	// pdata.Map.Remove swaps the last entry into the removed slot; OTLP
	// attribute order has no meaning, unlike span/event order.
	for _, request := range []*tracecollectorpb.ExportTraceServiceRequest{want, forwarded} {
		sortAttrs := func(attrs []*commonpb.KeyValue) {
			slices.SortFunc(attrs, func(a, b *commonpb.KeyValue) int { return strings.Compare(a.Key, b.Key) })
		}
		for _, rs := range request.ResourceSpans {
			sortAttrs(rs.Resource.Attributes)
			for _, scope := range rs.ScopeSpans {
				sortAttrs(scope.Scope.Attributes)
				for _, span := range scope.Spans {
					sortAttrs(span.Attributes)
					for _, event := range span.Events {
						sortAttrs(event.Attributes)
					}
				}
			}
		}
	}
	if !proto.Equal(want, forwarded) {
		t.Fatal("redaction changed witnesses/accounting or retained non-allowed attributes")
	}
}

func withoutUsageAttributes(attrs []*commonpb.KeyValue) []*commonpb.KeyValue {
	var kept []*commonpb.KeyValue
	for _, attr := range attrs {
		if !strings.HasPrefix(attr.Key, "gen_ai.usage.") {
			kept = append(kept, attr)
		}
	}
	return kept
}

func redactionMetricValues(t *testing.T, metrics string) map[string]float64 {
	t.Helper()
	values := map[string]float64{}
	for _, match := range regexp.MustCompile(`(?m)^(gen_ai_sketch_[a-z0-9_]+)`).FindAllStringSubmatch(metrics, -1) {
		for _, sample := range prometheusMetricSamples(t, metrics, match[1]) {
			labels, err := json.Marshal(sample.labels)
			if err != nil {
				t.Fatal(err)
			}
			values[match[1]+string(labels)] = sample.value
		}
	}
	if len(values) == 0 {
		t.Fatal("no original connector metrics to compare")
	}
	return values
}
