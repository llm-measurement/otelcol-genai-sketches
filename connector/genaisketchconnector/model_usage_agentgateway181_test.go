// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package genaisketchconnector

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/modelusage"
	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/summary"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

var agentGateway181Profiles = []struct{ identity, route string }{
	{modelIdentityAgentGateway181Chat, "/v1/chat/completions"},
	{modelIdentityAgentGateway181Responses, "/v1/responses"},
	{modelIdentityAgentGateway181Messages, "/v1/messages"},
}

var agentGateway181AllProfiles = append(slices.Clone(agentGateway181Profiles),
	struct{ identity, route string }{modelIdentityAgentGateway181Combined, "/v1/chat/completions"})

func agentGateway181Config(identity string) func(*Config) {
	return func(c *Config) {
		c.SummaryExport.ModelUsage.Identity = identity
		c.SummaryExport.ModelUsage.Models = map[string]string{
			"served": "public-model", "PRIVATE_SNAPSHOT": "public-model",
			"PRIVATE_RECOVERY": "recovery-model", "shared-route": "wrong-alias-model",
		}
		c.SummaryExport.ModelUsage.ResponseModels = nil
	}
}

func agentGateway181Capture(t *testing.T, name string) ptrace.Traces {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "integrations", "agentgateway", "captures", "1.8.1", name))
	if err != nil {
		t.Fatal(err)
	}
	traces, err := (&ptrace.JSONUnmarshaler{}).UnmarshalTraces(data)
	if err != nil {
		t.Fatal(err)
	}
	return traces
}

func agentGateway181Trace(route string, edit func(pcommon.Map)) ptrace.Traces {
	return modelTrace(100, func(a pcommon.Map) {
		a.PutStr("url.path", route)
		a.PutStr("gen_ai.request.model", "shared-route")
		a.PutStr("gen_ai.response.model", "PRIVATE_SNAPSHOT")
		if edit != nil {
			edit(a)
		}
	})
}

func TestAgentGateway181StrictIdentity(t *testing.T) {
	for _, profile := range agentGateway181Profiles {
		t.Run(profile.identity, func(t *testing.T) {
			s, _, _ := modelFixture(t, agentGateway181Config(profile.identity))
			cases := []struct {
				name string
				edit func(pcommon.Map)
				want string
			}{
				{"native-no-stream-marker", nil, "public-model"},
				{"missing-response", func(a pcommon.Map) { a.Remove("gen_ai.response.model") }, "__missing__"},
				{"empty-response", func(a pcommon.Map) { a.PutStr("gen_ai.response.model", "") }, "__missing__"},
				{"typed-response", func(a pcommon.Map) { a.PutInt("gen_ai.response.model", 1) }, "__unmapped__"},
				{"invalid-utf8-response", func(a pcommon.Map) { a.PutStr("gen_ai.response.model", string([]byte{255})) }, "__unmapped__"},
				{"long-response", func(a pcommon.Map) { a.PutStr("gen_ai.response.model", strings.Repeat("x", 257)) }, "__too_long__"},
				{"unknown-response", func(a pcommon.Map) { a.PutStr("gen_ai.response.model", "PRIVATE_UNKNOWN") }, "__unmapped__"},
				{"no-trimming", func(a pcommon.Map) { a.PutStr("gen_ai.response.model", " PRIVATE_SNAPSHOT") }, "__unmapped__"},
				{"no-prefix-stripping", func(a pcommon.Map) { a.PutStr("gen_ai.response.model", "openai/PRIVATE_SNAPSHOT") }, "__unmapped__"},
				{"missing-operation", func(a pcommon.Map) { a.Remove("gen_ai.operation.name") }, "__unmapped__"},
				{"empty-operation", func(a pcommon.Map) { a.PutStr("gen_ai.operation.name", "") }, "__unmapped__"},
				{"typed-operation", func(a pcommon.Map) { a.PutBool("gen_ai.operation.name", true) }, "__unmapped__"},
				{"wrong-operation", func(a pcommon.Map) { a.PutStr("gen_ai.operation.name", "embeddings") }, "__unmapped__"},
				{"missing-path", func(a pcommon.Map) { a.Remove("url.path") }, "__unmapped__"},
				{"empty-path", func(a pcommon.Map) { a.PutStr("url.path", "") }, "__unmapped__"},
				{"typed-path", func(a pcommon.Map) { a.PutInt("url.path", 1) }, "__unmapped__"},
				{"no-path-normalization", func(a pcommon.Map) { a.PutStr("url.path", profile.route+"/") }, "__unmapped__"},
				{"no-query-normalization", func(a pcommon.Map) { a.PutStr("url.path", profile.route+"?stream=true") }, "__unmapped__"},
				{"http-route-not-native-path", func(a pcommon.Map) { a.Remove("url.path"); a.PutStr("http.route", profile.route) }, "__unmapped__"},
				{"request-is-not-response", func(a pcommon.Map) {
					a.Remove("gen_ai.response.model")
					a.PutStr("gen_ai.request.model", "PRIVATE_SNAPSHOT")
				}, "__missing__"},
				{"dispatch-is-not-response", func(a pcommon.Map) {
					a.Remove("gen_ai.response.model")
					a.PutStr("agw.ai.original_model", "PRIVATE_SNAPSHOT")
				}, "__missing__"},
				{"response-does-not-require-request-confirmation", func(a pcommon.Map) { a.Remove("gen_ai.request.model") }, "public-model"},
				{"unrelated-stream-flag-does-not-split-profile", func(a pcommon.Map) { a.PutBool("gen_ai.request.stream", true) }, "public-model"},
			}
			for _, other := range agentGateway181Profiles {
				if other.route != profile.route {
					route := other.route
					cases = append(cases, struct {
						name string
						edit func(pcommon.Map)
						want string
					}{"cross-protocol-" + route, func(a pcommon.Map) { a.PutStr("url.path", route) }, "__unmapped__"})
				}
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					traces := agentGateway181Trace(profile.route, tc.edit)
					a := traces.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Attributes()
					if got := s.cfg.modelUsage.servedModelID(a); got != tc.want {
						t.Fatalf("got %s want %s", got, tc.want)
					}
					combined := *s.cfg.modelUsage
					combined.identity = modelIdentityAgentGateway181Combined
					want := tc.want
					if strings.HasPrefix(tc.name, "cross-protocol-") {
						want = "public-model"
					}
					if combined.servedModelID(a) != want {
						t.Fatal("combined profile differs from its matching standalone rule")
					}
				})
			}
			for _, key := range []string{"gen_ai.operation.name", "url.path", "gen_ai.response.model"} {
				t.Run("resource-only-"+key, func(t *testing.T) {
					traces := agentGateway181Trace(profile.route, nil)
					a := traces.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Attributes()
					value, _ := a.Get(key)
					value.CopyTo(traces.ResourceSpans().At(0).Resource().Attributes().PutEmpty(key))
					a.Remove(key)
					want := "__unmapped__"
					if key == "gen_ai.response.model" {
						want = "__missing__"
					}
					if s.cfg.modelUsage.servedModelID(a) != want {
						t.Fatal("resource repaired span-local identity")
					}
					combined := *s.cfg.modelUsage
					combined.identity = modelIdentityAgentGateway181Combined
					if combined.servedModelID(a) != want {
						t.Fatal("combined profile used resource fallback")
					}
				})
				for _, conflict := range []bool{false, true} {
					t.Run("duplicate-"+key+map[bool]string{false: "-same", true: "-conflict"}[conflict], func(t *testing.T) {
						traces := agentGateway181Trace(profile.route, nil)
						data, err := (&ptrace.JSONMarshaler{}).MarshalTraces(traces)
						if err != nil {
							t.Fatal(err)
						}
						var wire map[string]any
						if err := json.Unmarshal(data, &wire); err != nil {
							t.Fatal(err)
						}
						span := wire["resourceSpans"].([]any)[0].(map[string]any)["scopeSpans"].([]any)[0].(map[string]any)["spans"].([]any)[0].(map[string]any)
						for _, raw := range span["attributes"].([]any) {
							entry := raw.(map[string]any)
							if entry["key"] == key {
								if conflict {
									entry = map[string]any{"key": key, "value": map[string]any{"stringValue": "PRIVATE_CONFLICT"}}
								}
								span["attributes"] = append(span["attributes"].([]any), entry)
								break
							}
						}
						data, err = json.Marshal(wire)
						if err != nil {
							t.Fatal(err)
						}
						traces, err = (&ptrace.JSONUnmarshaler{}).UnmarshalTraces(data)
						if err != nil {
							t.Fatal(err)
						}
						if s.cfg.modelUsage.servedModelID(traces.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Attributes()) != "__unmapped__" {
							t.Fatal("duplicate native identity field accepted")
						}
						combined := *s.cfg.modelUsage
						combined.identity = modelIdentityAgentGateway181Combined
						if combined.servedModelID(traces.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Attributes()) != "__unmapped__" {
							t.Fatal("combined profile accepted duplicate identity")
						}
					})
				}
			}
		})
	}
}

func TestAgentGateway181NativeCaptureAndDefaultParity(t *testing.T) {
	for _, fixture := range []string{"native-profiles-r2.json", "native-profiles-cache.json"} {
		for _, profile := range agentGateway181AllProfiles {
			t.Run(fixture+"/"+profile.identity, func(t *testing.T) {
				s, e, clk := modelFixture(t, agentGateway181Config(profile.identity))
				base, be, _ := modelFixture(t, func(c *Config) { c.SummaryExport.ModelUsage = nil })
				be.epoch = e.epoch
				traces := agentGateway181Capture(t, fixture)
				if traces.SpanCount() != 12 {
					t.Fatal("native server/outbound span count changed")
				}
				version, _ := traces.ResourceSpans().At(0).Resource().Attributes().Get("service.version")
				if version.Str() != "1.8.1" || traces.ResourceSpans().At(0).ScopeSpans().At(0).Scope().Name() != "agentgateway" {
					t.Fatal("native capture version or instrumentation scope changed")
				}
				paths := map[string]int{}
				spans := traces.ResourceSpans().At(0).ScopeSpans().At(0).Spans()
				for i := 0; i < spans.Len(); i++ {
					a := spans.At(i).Attributes()
					if spans.At(i).Kind() != ptrace.SpanKindServer {
						continue
					}
					op, _ := a.Get("gen_ai.operation.name")
					route, _ := a.Get("url.path")
					response, _ := a.Get("gen_ai.response.model")
					status, _ := a.Get("http.response.status_code")
					if op.Str() != "chat" || response.Str() != "served" || status.Int() != 200 {
						t.Fatal("native route/response facts changed")
					}
					for _, key := range []string{"gen_ai.request.stream", "llm.is_streaming"} {
						if _, ok := a.Get(key); ok {
							t.Fatal("native capture acquired a stream marker")
						}
					}
					paths[route.Str()]++
				}
				for _, route := range agentGateway181Profiles {
					if paths[route.route] != 2 {
						t.Fatal(paths)
					}
				}
				got := mustConsumeTraces(t, s, traces)
				plain := mustConsumeTraces(t, base, traces)
				if !bytes.Equal(sortedMetricAttributeJSON(t, marshalMetrics(t, got)), sortedMetricAttributeJSON(t, marshalMetrics(t, plain))) {
					t.Fatal("identity altered native accounting metrics")
				}
				doc := exportDocs(t, s, e, clk.now.Add(time.Second))[0]
				old := exportDocs(t, base, be, clk.now.Add(time.Second))[0]
				input, read, write, reasoning := uint64(66), uint64(0), uint64(0), uint64(0)
				if fixture == "native-profiles-cache.json" {
					input, read, write = 80, 30, 4
				}
				if doc.Counters["requests"] != 6 || doc.Counters["input_tokens"] != input || doc.Counters["output_tokens"] != 18 || doc.Counters["cache_read_input_tokens"] != read || doc.Counters["cache_write_input_tokens"] != write || doc.Counters["reasoning_output_tokens"] != reasoning || doc.Counters["missing_token_usage"] != 0 {
					t.Fatal("native usage totals changed", doc.Counters)
				}
				matched, unmatched, buckets := uint64(2), uint64(4), 2
				if profile.identity == modelIdentityAgentGateway181Combined {
					matched, unmatched, buckets = 6, 0, 1
				}
				if doc.ModelUsage.Models["public-model"].Requests != matched || doc.ModelUsage.Models["__unmapped__"].Requests != unmatched || len(doc.ModelUsage.Models) != buckets {
					t.Fatal("native protocols cross-matched", doc.ModelUsage)
				}
				if fixture == "native-profiles-r2.json" && doc.ModelUsage.Models["public-model"].Excluded.MissingSplit != matched {
					t.Fatal("absent native cache split was invented")
				}
				if fixture == "native-profiles-cache.json" {
					row := doc.ModelUsage.Models["public-model"]
					if profile.identity == modelIdentityAgentGateway181Combined {
						if row.Complete.Requests != 2 || row.Complete.InputTokens != 36 || row.Complete.OutputTokens != 6 || row.Complete.CacheReadInputTokens != 10 || row.Complete.CacheWriteInputTokens != 4 || row.Excluded != (modelusage.Exclusions{MissingSplit: 4}) {
							t.Fatal("combined native split changed", row)
						}
					} else if profile.identity == modelIdentityAgentGateway181Messages {
						if row.Complete.Requests != 2 || row.Complete.InputTokens != 36 || row.Complete.OutputTokens != 6 || row.Complete.CacheReadInputTokens != 10 || row.Complete.CacheWriteInputTokens != 4 || row.Excluded != (modelusage.Exclusions{}) {
							t.Fatal("native Messages split changed", row)
						}
					} else if row.Complete.Requests != 0 || row.Excluded.MissingSplit != 2 {
						t.Fatal("absent OpenAI cache-write split was invented", row)
					}
				}
				doc.ModelUsage = nil
				a, err := doc.MarshalBinary()
				if err != nil {
					t.Fatal(err)
				}
				b, err := old.MarshalBinary()
				if err != nil || !bytes.Equal(a, b) {
					t.Fatal("native base summary bytes changed", err)
				}
			})
		}
	}
}

func TestAgentGateway181ExplicitReasoningAliases(t *testing.T) {
	for _, profile := range agentGateway181AllProfiles {
		for _, tc := range []struct {
			name                                        string
			native, standard                            any
			resourceOnly                                bool
			tokens, reported, invalid, conflict, subset uint64
		}{
			{name: "native", native: int64(1), tokens: 1, reported: 1},
			{name: "standard-fallback", standard: int64(1), tokens: 1, reported: 1},
			{name: "aliases-agree-not-added", native: int64(1), standard: int64(1), tokens: 1, reported: 1},
			{name: "aliases-conflict-native-first", native: int64(1), standard: int64(2), tokens: 1, reported: 1, conflict: 1},
			{name: "invalid-native-valid-fallback", native: int64(-1), standard: int64(2), tokens: 2, reported: 1, invalid: 1},
			{name: "invalid-native-only", native: "malformed", invalid: 1},
			{name: "missing-is-not-reported-zero"},
			{name: "explicit-zero-is-reported", native: int64(0), reported: 1},
			{name: "resource-is-not-span-usage", native: int64(1), resourceOnly: true},
			{name: "subset-violation-does-not-increase-output", native: int64(4), tokens: 4, reported: 1, subset: 1},
		} {
			t.Run(profile.identity+"/"+tc.name, func(t *testing.T) {
				s, e, clk := modelFixture(t, func(c *Config) {
					agentGateway181Config(profile.identity)(c)
					c.Weights.ReasoningOutputTokensFrom = []string{"gen_ai.usage.reasoning_tokens", "gen_ai.usage.reasoning.output_tokens"}
				})
				traces := agentGateway181Trace(profile.route, func(a pcommon.Map) {
					a.PutInt("gen_ai.usage.input_tokens", 11)
					a.PutInt("gen_ai.usage.output_tokens", 3)
					for key, value := range map[string]any{"gen_ai.usage.reasoning_tokens": tc.native, "gen_ai.usage.reasoning.output_tokens": tc.standard} {
						if value != nil {
							if err := a.PutEmpty(key).FromRaw(value); err != nil {
								t.Fatal(err)
							}
						}
					}
				})
				if tc.resourceOnly {
					a := traces.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Attributes()
					v, _ := a.Get("gen_ai.usage.reasoning_tokens")
					v.CopyTo(traces.ResourceSpans().At(0).Resource().Attributes().PutEmpty("gen_ai.usage.reasoning_tokens"))
					a.Remove("gen_ai.usage.reasoning_tokens")
				}
				mustConsumeTraces(t, s, traces)
				doc := exportDocs(t, s, e, clk.now.Add(time.Second))[0]
				for key, want := range map[string]uint64{
					"input_tokens": 11, "output_tokens": 3, "reasoning_output_tokens": tc.tokens,
					"token_observations.reasoning_output.reported":         tc.reported,
					"token_observations.reasoning_output.invalid":          tc.invalid,
					"token_observations.reasoning_output.conflict":         tc.conflict,
					"token_observations.reasoning_output.subset_violation": tc.subset,
				} {
					if doc.Counters[key] != want {
						t.Fatalf("%s: got %d want %d", key, doc.Counters[key], want)
					}
				}
				row := doc.ModelUsage.Models["public-model"]
				if row.Complete.Requests != 1 || row.Complete.OutputTokens != 3 || row.Fields.Output.Tokens != 3 {
					t.Fatal("reasoning subset changed the inclusive pricing output", row)
				}
			})
		}
	}
}

func TestAgentGateway181NativeReasoningOverrideParity(t *testing.T) {
	for _, profile := range agentGateway181AllProfiles {
		t.Run(profile.identity, func(t *testing.T) {
			withReasoning := func(c *Config) {
				c.Weights.ReasoningOutputTokensFrom = []string{"gen_ai.usage.reasoning_tokens", "gen_ai.usage.reasoning.output_tokens"}
			}
			s, e, clk := modelFixture(t, func(c *Config) { agentGateway181Config(profile.identity)(c); withReasoning(c) })
			base, be, _ := modelFixture(t, func(c *Config) { c.SummaryExport.ModelUsage = nil; withReasoning(c) })
			be.epoch = e.epoch
			traces := agentGateway181Capture(t, "native-profiles-cache.json")
			got := mustConsumeTraces(t, s, traces)
			plain := mustConsumeTraces(t, base, traces)
			if !bytes.Equal(sortedMetricAttributeJSON(t, marshalMetrics(t, got)), sortedMetricAttributeJSON(t, marshalMetrics(t, plain))) {
				t.Fatal("identity changed explicit reasoning accounting")
			}
			doc := exportDocs(t, s, e, clk.now.Add(time.Second))[0]
			old := exportDocs(t, base, be, clk.now.Add(time.Second))[0]
			for key, want := range map[string]uint64{"requests": 6, "input_tokens": 80, "output_tokens": 18,
				"cache_read_input_tokens": 30, "cache_write_input_tokens": 4, "reasoning_output_tokens": 4,
				"token_observations.reasoning_output.reported": 4, "token_observations.reasoning_output.conflict": 0,
				"token_observations.reasoning_output.invalid": 0, "token_observations.reasoning_output.subset_violation": 0} {
				if doc.Counters[key] != want {
					t.Fatalf("%s: got %d want %d", key, doc.Counters[key], want)
				}
			}
			doc.ModelUsage = nil
			a, err := doc.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			b, err := old.MarshalBinary()
			if err != nil || !bytes.Equal(a, b) {
				t.Fatal("explicit reasoning profile changed base summary bytes", err)
			}
		})
	}
}

func TestAgentGateway181RecoveryPrivacyAndUsageParity(t *testing.T) {
	for _, profile := range agentGateway181AllProfiles {
		t.Run(profile.identity, func(t *testing.T) {
			s, e, clk := modelFixture(t, agentGateway181Config(profile.identity))
			base, be, _ := modelFixture(t, func(c *Config) { c.SummaryExport.ModelUsage = nil })
			be.epoch = e.epoch
			var first summary.Envelope
			for i, edit := range []func(pcommon.Map){
				nil,
				func(a pcommon.Map) { a.Remove("gen_ai.response.model") },
				func(a pcommon.Map) { a.PutStr("gen_ai.response.model", "PRIVATE_RECOVERY") },
				func(a pcommon.Map) { a.PutStr("gen_ai.response.model", "PRIVATE_UNKNOWN") },
				nil,
				func(a pcommon.Map) { a.Remove("gen_ai.usage.input_tokens") },
			} {
				traces := agentGateway181Trace(profile.route, edit)
				a := mustConsumeTraces(t, s, traces)
				b := mustConsumeTraces(t, base, traces)
				metrics := sortedMetricAttributeJSON(t, marshalMetrics(t, a))
				if !bytes.Equal(metrics, sortedMetricAttributeJSON(t, marshalMetrics(t, b))) || bytes.Contains(metrics, []byte("PRIVATE_")) {
					t.Fatal("identity changed or leaked through metrics")
				}
				if i == 1 {
					first = exportDocs(t, s, e, clk.now.Add(time.Second))[0]
					exportDocs(t, base, be, clk.now.Add(time.Second))
				}
			}
			doc := exportDocs(t, s, e, clk.now.Add(2*time.Second))[0]
			old := exportDocs(t, base, be, clk.now.Add(2*time.Second))[0]
			public := doc.ModelUsage.Models["public-model"]
			if public.Requests != 3 || public.Complete.Requests != 2 || public.Complete.InputTokens != 200 || public.Excluded != (modelusage.Exclusions{MissingSplit: 1}) || doc.ModelUsage.Models["__missing__"].Requests != 1 || doc.ModelUsage.Models["__unmapped__"].Requests != 1 || doc.ModelUsage.Models["recovery-model"].Requests != 1 {
				t.Fatal("recovery repaired history or identity supplied usage", doc.ModelUsage)
			}
			merged, err := summary.Combine([]summary.Envelope{first, doc, first, doc}, []string{"producer"})
			if err != nil || !reflect.DeepEqual(merged.Counters, doc.Counters) || !reflect.DeepEqual(merged.ModelUsage, doc.ModelUsage) {
				t.Fatal("replayed recovery changed cumulative accounting", err)
			}
			encoded, err := doc.MarshalBinary()
			if err != nil || bytes.Contains(encoded, []byte("PRIVATE_")) {
				t.Fatal("private identity escaped summary", err)
			}
			for _, payload := range doc.Sketches {
				if bytes.Contains(payload.Data, []byte("PRIVATE_")) {
					t.Fatal("private identity escaped sketch state")
				}
			}
			doc.ModelUsage = nil
			a, err := doc.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			b, err := old.MarshalBinary()
			if err != nil || !bytes.Equal(a, b) {
				t.Fatal("recovery changed default summary bytes", err)
			}
		})
	}
}

func TestAgentGateway181ContractsAndValidation(t *testing.T) {
	c := defaultConfig()
	c.Slices = []SliceConfig{{Name: "model", Keys: []string{"gen_ai.request.model"}}}
	c.SummaryExport = SummaryExportConfig{Directory: t.TempDir(), ModelUsage: &ModelUsageConfig{Slice: "model"}}
	contracts := map[string]bool{}
	for _, profile := range agentGateway181AllProfiles {
		agentGateway181Config(profile.identity)(c)
		contract, err := modelUsageContract(c, "validation")
		if err != nil || contracts[contract] {
			t.Fatal("new protocol reused a contract", err)
		}
		contracts[contract] = true
		c.SummaryExport.ModelUsage.Models["PRIVATE_SNAPSHOT"] = "other-model"
		changed, err := modelUsageContract(c, "validation")
		if err != nil || changed == contract {
			t.Fatal("response map not bound to contract", err)
		}
		for _, responses := range []map[string]string{{}, {"PRIVATE_RESPONSE": "public-model"}} {
			c.SummaryExport.ModelUsage.ResponseModels = responses
			if _, err := compileModelUsage(c); err == nil || strings.Contains(err.Error(), "PRIVATE_") {
				t.Fatal("separate response map accepted or echoed", err)
			}
		}
	}
	for _, identity := range []string{"", modelIdentityAgentGateway, modelIdentityEnvoy, modelIdentityLiteLLM, modelIdentityLiteLLMStream, modelIdentityLiteLLMResponses, modelIdentityLiteLLMMessages, modelIdentityLiteLLMCombined, modelIdentityLiteLLMCombinedV2} {
		servedFixtureConfig(c)
		c.SummaryExport.ModelUsage.Identity = identity
		if identity == "" || identity == modelIdentityAgentGateway || identity == modelIdentityEnvoy || identity == modelIdentityLiteLLMStream {
			c.SummaryExport.ModelUsage.ResponseModels = nil
		}
		contract, err := modelUsageContract(c, "validation")
		if err != nil || contracts[contract] {
			t.Fatal("new profile reused default/old contract", err)
		}
	}
	if err := validateServedModelUsage(&ModelUsageConfig{Identity: "agentgateway-1.8.1-chat-stream-v1"}); err == nil {
		t.Fatal("invented stream-only profile accepted")
	}
}
