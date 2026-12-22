//go:build integration

// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package integration

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/summary"
	"go.opentelemetry.io/collector/pdata/ptrace"
	tracecollectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

func agentGateway181NativeRequest(t *testing.T, name string) *tracecollectorpb.ExportTraceServiceRequest {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "examples", "integrations", "agentgateway", "captures", "1.8.1", name))
	if err != nil {
		t.Fatal(err)
	}
	traces, err := (&ptrace.JSONUnmarshaler{}).UnmarshalTraces(data)
	if err != nil {
		t.Fatal(err)
	}
	data, err = (&ptrace.ProtoMarshaler{}).MarshalTraces(traces)
	if err != nil {
		t.Fatal(err)
	}
	request := new(tracecollectorpb.ExportTraceServiceRequest)
	if err := proto.Unmarshal(data, request); err != nil {
		t.Fatal(err)
	}
	return request
}

// Replays captured native spans over real OTLP gRPC to the native Collector or GENAI_TEST_IMAGE.
// It starts at most two Collector instances per subtest.
func TestAgentGateway181ModelUsageProfilesRealOTLP(t *testing.T) {
	binary := filepath.Join(repoRoot(t), "dist", "otelcol-genai-sketches")
	timeout := 75 * time.Second
	if os.Getenv("GENAI_TEST_IMAGE") == "" {
		requireExecutable(t, binary)
	} else {
		// Allow extra startup time for the exact image under platform emulation.
		timeout = 120 * time.Second
	}
	contracts := map[string]bool{}
	for _, api := range []struct{ identity, route string }{
		{"agentgateway-1.8.1-chat-v1", "/v1/chat/completions"},
		{"agentgateway-1.8.1-responses-v1", "/v1/responses"},
		{"agentgateway-1.8.1-messages-v1", "/v1/messages"},
		{"agentgateway-1.8.1-v1", "/v1/chat/completions"},
	} {
		t.Run(api.identity, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			config := map[string]any{"slice": "model", "identity": api.identity,
				"models": map[string]string{"served": "public-model", "PRIVATE_RECOVERY": "recovery-model", "good": "wrong-alias-model", "msg": "wrong-alias-model"}}
			withReasoning := func(connector map[string]any) {
				weights, _ := connector["weights"].(map[string]any)
				if weights == nil {
					weights = map[string]any{}
				}
				weights["reasoning_output_tokens_from"] = []string{"gen_ai.usage.reasoning_tokens", "gen_ai.usage.reasoning.output_tokens"}
				connector["weights"] = weights
			}
			profile := startModelUsageProfile(t, ctx, binary, config, withReasoning)
			baseline := startModelUsageProfile(t, ctx, binary, nil, withReasoning)
			if profile.idle.ModelUsage == nil || len(profile.idle.ModelUsage.Models) != 0 || baseline.idle.ModelUsage != nil || profile.idle.AccountingID != baseline.idle.AccountingID {
				t.Fatal("idle/default contract changed")
			}
			contract := profile.idle.ModelUsage.ContractID
			if contract == "" || contracts[contract] {
				t.Fatal("profile contract reused")
			}
			contracts[contract] = true
			combined := api.identity == "agentgateway-1.8.1-v1"
			matched, unmatched := uint64(2), uint64(4)
			if combined {
				matched, unmatched = 6, 0
			}
			var first summary.Envelope
			var original *tracepb.Span
			for i, name := range []string{"native-profiles-r2.json", "native-profiles-cache.json"} {
				request := agentGateway181NativeRequest(t, name)
				for _, resource := range request.ResourceSpans {
					for _, scope := range resource.ScopeSpans {
						for _, span := range scope.Spans {
							if span.Kind == tracepb.Span_SPAN_KIND_SERVER && original == nil {
								original = proto.Clone(span).(*tracepb.Span)
							}
						}
					}
				}
				exportModelUsageProfile(t, ctx, profile.client, request)
				exportModelUsageProfile(t, ctx, baseline.client, request)
				doc := waitSummary(t, profile.dir, uint64(6*(i+1)))
				if doc.ModelUsage == nil || doc.ModelUsage.Models["public-model"].Requests != matched*uint64(i+1) || doc.ModelUsage.Models["__unmapped__"].Requests != unmatched*uint64(i+1) {
					t.Fatal("native protocol cross-match or outbound double count", doc.ModelUsage)
				}
				if doc.Counters["reasoning_output_tokens"] != uint64(i*4) || doc.Counters["token_observations.reasoning_output.reported"] != uint64(i*4) {
					t.Fatal("explicit native reasoning mapping lost known subsets or invented missing values", doc.Counters)
				}
				if i == 0 {
					first = doc
				}
			}
			if original == nil {
				t.Fatal("native server span absent")
			}
			// These are explicit synthetic mutations, not new native captures.
			synthetic := traceRequest(make([]otlpSpanSpec, 7)...)
			synthetic.ResourceSpans[0].Resource.Attributes = append(synthetic.ResourceSpans[0].Resource.Attributes,
				stringKV("gen_ai.response.model", "served"), stringKV("url.path", api.route), stringKV("gen_ai.operation.name", "chat"))
			spans := synthetic.ResourceSpans[0].ScopeSpans[0].Spans
			for i := range spans {
				spans[i].Name = original.Name
				spans[i].Kind = original.Kind
				spans[i].Attributes = proto.Clone(original).(*tracepb.Span).Attributes
				replaceProfileAttribute(spans[i], "url.path", stringKV("url.path", api.route))
				spans[i].Attributes = append(spans[i].Attributes, stringKV("enduser.id", "PRIVATE_USER"),
					stringKV("gen_ai.request.prompt", "PRIVATE_PROMPT"), stringKV("gen_ai.conversation.id", "PRIVATE_SESSION"))
			}
			replaceProfileAttribute(spans[0], "gen_ai.response.model")
			replaceProfileAttribute(spans[1], "gen_ai.response.model", stringKV("gen_ai.response.model", "PRIVATE_UNKNOWN"))
			replaceProfileAttribute(spans[2], "gen_ai.response.model", stringKV("gen_ai.response.model", "PRIVATE_RECOVERY"))
			spans[3].Attributes = append(spans[3].Attributes, stringKV("gen_ai.response.model", "served"))
			// Keep the native served identity while removing primary usage, never replacing it with zero.
			replaceProfileAttribute(spans[4], "gen_ai.usage.input_tokens")
			replaceProfileAttribute(spans[5], "gen_ai.usage.output_tokens")
			replaceProfileAttribute(spans[6], "gen_ai.usage.input_tokens")
			replaceProfileAttribute(spans[6], "gen_ai.usage.output_tokens")
			missing := proto.Clone(synthetic).(*tracecollectorpb.ExportTraceServiceRequest)
			missing.ResourceSpans[0].ScopeSpans[0].Spans = missing.ResourceSpans[0].ScopeSpans[0].Spans[:1]
			exportModelUsageProfile(t, ctx, profile.client, missing)
			beforeRecovery := waitSummary(t, profile.dir, 13)
			if beforeRecovery.ModelUsage.Models["__missing__"].Requests != 1 {
				t.Fatal("resource/request repaired missing response")
			}
			synthetic.ResourceSpans[0].ScopeSpans[0].Spans = spans[1:]
			exportModelUsageProfile(t, ctx, profile.client, synthetic)
			latest := waitSummary(t, profile.dir, 19)
			exportModelUsageProfile(t, ctx, baseline.client, missing)
			exportModelUsageProfile(t, ctx, baseline.client, synthetic)
			base := waitSummary(t, baseline.dir, 19)
			rows := latest.ModelUsage.Models
			if latest.ModelUsage.ContractID != contract || rows["public-model"].Requests != 2*matched+3 || rows["__unmapped__"].Requests != 2*unmatched+2 || rows["__missing__"].Requests != 1 || rows["recovery-model"].Requests != 1 {
				t.Fatal("recovery changed old identity or accepted duplicate response", rows)
			}
			beforeUsage := beforeRecovery.ModelUsage.Models["public-model"]
			usage := rows["public-model"]
			wantInput, wantOutput := beforeUsage.Fields.Input, beforeUsage.Fields.Output
			wantInput.Reported++
			wantInput.Missing += 2
			wantInput.Tokens += 11
			wantOutput.Reported++
			wantOutput.Missing += 2
			wantOutput.Tokens += 3
			wantExcluded := beforeUsage.Excluded
			wantExcluded.MissingSplit += 3
			if usage.Fields.Input != wantInput || usage.Fields.Output != wantOutput ||
				usage.Excluded != wantExcluded || !reflect.DeepEqual(usage.Complete, beforeUsage.Complete) {
				t.Fatal("incomplete primary usage lost served identity, inferred zero, or entered complete cohort", usage)
			}
			for key, want := range map[string]uint64{"requests": 19, "input_tokens": 201, "output_tokens": 51, "cache_read_input_tokens": 30, "cache_write_input_tokens": 4, "reasoning_output_tokens": 4, "token_observations.reasoning_output.reported": 4, "token_observations.input.reported": 17, "token_observations.input.missing": 2, "token_observations.output.reported": 17, "token_observations.output.missing": 2, "missing_token_usage": 3} {
				if latest.Counters[key] != want {
					t.Fatalf("%s: got %d want %d", key, latest.Counters[key], want)
				}
			}
			plain := latest
			plain.ModelUsage = nil
			plain.Epoch, plain.Sequence, plain.EmittedAt = base.Epoch, base.Sequence, base.EmittedAt
			plain.ObservedStart, plain.ObservedEnd = base.ObservedStart, base.ObservedEnd
			a, err := plain.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			b, err := base.MarshalBinary()
			if err != nil || !bytes.Equal(a, b) {
				t.Fatal("profile changed default summary bytes", err)
			}
			merged, err := summary.Combine([]summary.Envelope{latest, first, beforeRecovery, latest}, []string{"producer"})
			if err != nil || !reflect.DeepEqual(merged.Counters, latest.Counters) || !reflect.DeepEqual(merged.ModelUsage, latest.ModelUsage) {
				t.Fatal("replayed recovery changed cumulative snapshot", err)
			}
			if _, err := summary.Combine([]summary.Envelope{base, latest}, []string{"producer"}); err == nil {
				t.Fatal("default/profile contracts combined")
			}
			for _, p := range []*modelUsageProfileProducer{profile, baseline} {
				metrics := scrapeEventually(t, p.prom, regexp.MustCompile(`(?m)^gen_ai_sketch_requests_total\{`))
				if got := sumPrometheusMetric(t, metrics, "gen_ai_sketch_requests_total"); got != 19 {
					t.Fatalf("metric request total %d", got)
				}
				logs := waitForOutputEventually(t, p.logs, regexp.MustCompile(`genaisketch topk snapshot`))
				if strings.Contains(metrics+logs, "PRIVATE_") {
					t.Fatal("private identity escaped metrics or logs")
				}
				paths, err := filepath.Glob(filepath.Join(p.dir, "*.json"))
				if err != nil {
					t.Fatal(err)
				}
				for _, path := range paths {
					data, err := os.ReadFile(path)
					if err != nil || bytes.Contains(data, []byte("PRIVATE_")) {
						t.Fatal("private identity escaped summary", err)
					}
					doc, err := summary.Parse(data)
					if err != nil {
						t.Fatal(err)
					}
					for _, payload := range doc.Sketches {
						if bytes.Contains(payload.Data, []byte("PRIVATE_")) {
							t.Fatal("private identity escaped sketch state")
						}
					}
				}
			}
			t.Logf("%s: 24 native spans + 7 mutations, 19 model attempts; native accounting and privacy parity", api.identity)
		})
	}
	if len(contracts) != 4 {
		t.Fatalf("got %d distinct native profile contracts", len(contracts))
	}
}
