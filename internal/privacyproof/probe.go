// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

// Package privacyproof exercises and scans the same exported surfaces as the
// collector's sentinel integration tests. It never calls a model provider.
package privacyproof

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	tracecollectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

type Probe struct {
	Model   string
	TraceID []byte
	spanID  []byte
	values  []string
}

func NewProbe() (Probe, error) {
	identity := make([]byte, 24)
	if _, err := rand.Read(identity); err != nil {
		return Probe{}, err
	}
	id := hex.EncodeToString(identity[:16])
	return Probe{
		Model:   "privacy-proof-" + id,
		TraceID: identity[:16], spanID: identity[16:],
		values: []string{"FAKE_USER_" + id, "FAKE_SESSION_" + id,
			"FAKE_PROMPT_" + id, "fake-" + id + "@example.invalid",
			"FAKE_TOKEN_" + id + "_NOT_A_CREDENTIAL"},
	}, nil
}

func (p Probe) Values() []string { return append([]string(nil), p.values...) }

func (p Probe) Request() *tracecollectorpb.ExportTraceServiceRequest {
	attrs := []*commonpb.KeyValue{}
	put := func(key, value string) {
		attrs = append(attrs, &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}}})
	}
	put("gen_ai.operation.name", "chat")
	put("gen_ai.request.model", p.Model)
	for _, key := range []string{"user.id", "enduser.id", "llm.user", "metadata.user_api_key_end_user_id", "agentgateway.user", "agentgateway.group"} {
		put(key, p.values[0])
	}
	for _, key := range []string{"session.id", "gen_ai.conversation.id", "agentgateway.session"} {
		put(key, p.values[1])
	}
	for _, key := range []string{"gen_ai.request.prompt", "gen_ai.input.messages"} {
		put(key, p.values[2])
	}
	put("user.email", p.values[3])
	put("http.request.header.authorization", "Bearer "+p.values[4])
	for key, value := range map[string]int64{"gen_ai.usage.input_tokens": 11, "gen_ai.usage.output_tokens": 7} {
		attrs = append(attrs, &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: value}}})
	}
	now := uint64(time.Now().UnixNano())
	return &tracecollectorpb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource:   &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "privacy-proof"}}}}},
		ScopeSpans: []*tracepb.ScopeSpans{{Scope: &commonpb.InstrumentationScope{Name: "privacy-proof"}, Spans: []*tracepb.Span{{TraceId: p.TraceID, SpanId: p.spanID, Name: "chat privacy-proof", Kind: tracepb.Span_SPAN_KIND_CLIENT, StartTimeUnixNano: now - 1_000_000, EndTimeUnixNano: now, Attributes: attrs}}}},
	}}}
}
