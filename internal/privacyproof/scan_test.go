// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/frequentitems"
	sketchhash "github.com/llm-measurement/llm-sketchkit/go/sketchkit/hash"
	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/summary"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"

	"google.golang.org/protobuf/encoding/protojson"
)

func TestScanPositiveControls(t *testing.T) {
	probe, err := NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range probe.Values() {
		escaped, _ := json.Marshal(value)
		unicode := strings.ReplaceAll(string(escaped), "F", `\u0046`)
		payload, _ := json.Marshal(map[string]any{"sketches": map[string]any{"top_users": map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("binary " + value))}}})
		log, _ := json.Marshal(map[string]string{"payload_json": string(payload)})
		for _, surface := range [][]byte{[]byte("metric{user=\"" + value + "\"} 1"), escaped, []byte(unicode), payload, log} {
			if Scan(surface, probe.Values()) == nil {
				t.Fatal("planted canary escaped scanner")
			}
		}
	}
	data, err := protojson.Marshal(probe.Request())
	if err != nil {
		t.Fatal(err)
	}
	if Scan(data, probe.Values()) == nil {
		t.Fatal("unredacted forwarded copy passed")
	}
	if Scan([]byte(`{"payload_json":"{\"data\":\"c2FmZQ==\"}"}`), probe.Values()) != nil {
		t.Fatal("safe nested payload failed")
	}
	if Scan([]byte(`{"data":"not base64!"}`), probe.Values()) == nil {
		t.Fatal("unreadable payload passed")
	}
	if Scan(make([]byte, MaxSurfaceBytes+1), probe.Values()) == nil {
		t.Fatal("oversize surface passed")
	}
	if Scan([]byte("safe"), []string{""}) == nil {
		t.Fatal("empty canary passed")
	}
}

func TestProbeNativeAgentGatewayIdentities(t *testing.T) {
	probe, err := NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	values := probe.Values()
	if len(values) != 5 {
		t.Fatal("native attribute aliases changed the five-canary scope")
	}
	attributes := probe.Request().ResourceSpans[0].ScopeSpans[0].Spans[0].Attributes
	for key, want := range map[string]string{
		"agentgateway.user": values[0], "agentgateway.group": values[0], "agentgateway.session": values[1],
	} {
		t.Run(key, func(t *testing.T) {
			var found *commonpb.KeyValue
			count := 0
			for _, attribute := range attributes {
				if attribute.Key == key {
					found = attribute
					count++
				}
			}
			if count != 1 || found.GetValue().GetStringValue() != want {
				t.Fatal("native identity is absent, duplicated or not mapped to the existing canary")
			}
			// Isolate this native field so legacy aliases cannot detect its leak.
			request := probe.Request()
			span := request.ResourceSpans[0].ScopeSpans[0].Spans[0]
			span.Attributes = []*commonpb.KeyValue{found}
			forwarded, err := MarshalTraceJSON(request)
			if err != nil {
				t.Fatal(err)
			}
			if Scan(forwarded, values) == nil {
				t.Fatal("unredacted native identity passed the scanner")
			}
			span.Attributes = nil
			removed, err := MarshalTraceJSON(request)
			if err != nil {
				t.Fatal(err)
			}
			if err := Scan(removed, values); err != nil {
				t.Fatal("removing the native identity did not clear the control", err)
			}
		})
	}
}

func TestTypedSketchCannotBeMistakenForQuotedJSON(t *testing.T) {
	sketch, err := frequentitems.New(frequentitems.ProfileSmall, sketchhash.ToolErrorV1, sketchhash.HMACSHA25664)
	if err != nil {
		t.Fatal(err)
	}
	data, err := sketch.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(summary.Payload{Kind: "frequent_items", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if err := Scan(payload, []string{"FAKE_PRIVATE"}); err != nil {
		t.Fatal("valid canonical protobuf rejected", err)
	}
	inner := []byte(`{"data":"` + base64.StdEncoding.EncodeToString([]byte("FAKE_PRIVATE")) + `"}`)
	forged, _ := json.Marshal(summary.Payload{Kind: "frequent_items", Data: inner})
	if Scan(forged, []string{"FAKE_PRIVATE"}) == nil {
		t.Fatal("claimed sketch kind bypassed actual codec validation")
	}
}

func TestScanDistinguishesIPv6ListenersFromStructuredPayloads(t *testing.T) {
	for _, endpoint := range []string{"[::]:4317", "[2001:db8::1]:8889"} {
		data, err := json.Marshal(map[string]string{"endpoint": endpoint})
		if err != nil {
			t.Fatal(err)
		}
		if err := Scan(data, []string{"FAKE_PRIVATE"}); err != nil {
			t.Fatalf("valid collector listener rejected: %v", err)
		}
	}
	for _, text := range []string{`["\u0046AKE_PRIVATE"]`, `["safe"`, `[::]:not-a-port`} {
		data, err := json.Marshal(map[string]string{"endpoint": text})
		if err != nil {
			t.Fatal(err)
		}
		if Scan(data, []string{"FAKE_PRIVATE"}) == nil {
			t.Fatal("private or malformed structured payload passed as an endpoint")
		}
	}
}

func TestScanSharesWorkAndCancellationAcrossBodies(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ScanBodies(ctx, [][]byte{[]byte("safe")}, []string{"private"}) == nil {
		t.Fatal("cancelled scan passed")
	}
	block := bytes.Repeat([]byte(" "), 1<<20)
	bodies := make([][]byte, 65)
	for i := range bodies {
		bodies[i] = block
	}
	if ScanBodies(context.Background(), bodies, []string{"private"}) == nil {
		t.Fatal("per-document reset bypassed shared work limit")
	}
}

func TestProbeNeverNeedsCredentials(t *testing.T) {
	a, err := NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	if a.Model == b.Model || string(a.TraceID) == string(b.TraceID) {
		t.Fatal("probe identities reused")
	}
	if len(a.Values()) != 5 || !strings.Contains(a.Values()[3], "example.invalid") || !strings.Contains(a.Values()[4], "NOT_A_CREDENTIAL") {
		t.Fatal("not the five fake canaries")
	}
	values := a.Values()
	values[0] = "changed"
	if a.Values()[0] == "changed" {
		t.Fatal("values escaped by reference")
	}
}
