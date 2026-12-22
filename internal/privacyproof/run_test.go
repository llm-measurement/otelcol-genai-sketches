// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/summary"
	tracecollectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

func runFixture(t *testing.T, leak string, stale bool) (Plan, *int) {
	t.Helper()
	dir := t.TempDir()
	config := filepath.Join(dir, "collector.yaml")
	if err := os.WriteFile(config, []byte(testConfig), 0600); err != nil {
		t.Fatal(err)
	}
	summaries := filepath.Join(dir, "summaries")
	if err := os.Mkdir(summaries, 0700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var metrics, logs, traces []byte
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/v1/traces":
			calls++
			body, err := readBounded(r.Body, MaxSurfaceBytes)
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			req, err := parseTraceJSON(body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			if !stale {
				span := req.ResourceSpans[0].ScopeSpans[0].Spans[0]
				modelValue, userValue := "", ""
				for _, attr := range span.Attributes {
					if attr.Key == "gen_ai.request.model" {
						modelValue = attr.Value.GetStringValue()
					}
					if attr.Key == "user.id" {
						userValue = attr.Value.GetStringValue()
					}
				}
				metrics = []byte("# TYPE gen_ai_sketch_requests_total counter\ngen_ai_sketch_requests_total{slice_value=" + strconv.Quote("gen_ai.request.model="+modelValue) + "} 1\n")
				payload, _ := json.Marshal(map[string]any{"slices": []map[string]string{{"slice_value": "gen_ai.request.model=" + modelValue}}})
				logs, _ = json.Marshal(map[string]string{"msg": "genaisketch topk snapshot", "payload_json": string(payload)})
				logs = append(logs, '\n')
				forward := proto.Clone(req).(*tracecollectorpb.ExportTraceServiceRequest)
				forward.ResourceSpans[0].ScopeSpans[0].Spans[0].Attributes = nil
				if leak == "traces" {
					traces = body
				} else {
					traces, _ = MarshalTraceJSON(forward)
				}
				if leak == "metrics" {
					metrics = append(metrics, []byte("leak{value="+strconv.Quote(userValue)+"} 1\n")...)
				}
				if leak == "logs" {
					logs = append(logs, []byte(userValue)...)
				}
				now := time.Now().UnixNano()
				start := time.Now().Truncate(time.Hour).UnixNano()
				doc := summary.Envelope{Version: 1, Sequence: 1, ProducerID: "probe", Epoch: "synthetic", ScopeID: "probe", KeyID: "key", AccountingID: "probe", WindowStart: start, WindowDuration: int64(time.Hour), ObservedStart: start, ObservedEnd: now, EmittedAt: now, Counters: map[string]uint64{"requests": 1}, Sketches: map[string]summary.Payload{}}
				if leak == "summaries" {
					doc.ScopeID = userValue
				}
				encoded, err := doc.MarshalBinary()
				if err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
				if err := os.WriteFile(filepath.Join(summaries, "summary.json"), encoded, 0600); err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
			}
			_, _ = w.Write([]byte("{}"))
		case "/metrics":
			_, _ = w.Write(metrics)
		case "/logs":
			_, _ = w.Write(logs)
		case "/traces":
			_, _ = w.Write(traces)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	return Plan{Config: config, OTLPHTTP: Target{URL: server.URL + "/v1/traces"}, QuietWindow: true, Surfaces: map[string]Target{
		"metrics/prometheus": {URL: server.URL + "/metrics"}, "logs/genaisketch": {URL: server.URL + "/logs"}, "summaries/genaisketch": {Directory: summaries}, "traces/otlp_http/backend": {URL: server.URL + "/traces"},
	}}, &calls
}

func TestRunEverySurfaceAndPlantedLeaks(t *testing.T) {
	for _, leak := range []string{"", "metrics", "logs", "summaries", "traces"} {
		t.Run("leak_"+leak, func(t *testing.T) {
			plan, calls := runFixture(t, leak, false)
			report, err := Run(context.Background(), plan, time.Second)
			if *calls != 1 {
				t.Fatal("canary not sent exactly once", *calls)
			}
			if leak == "" {
				if err != nil || !report.Passed {
					t.Fatalf("safe surfaces failed: %+v %v", report, err)
				}
				for _, result := range report.Surfaces {
					if result.Status != "PASS" || result.Bytes == 0 || result.SHA256 == "" {
						t.Fatal("empty evidence passed", result)
					}
				}
			} else {
				if err == nil || report.Passed {
					t.Fatal("planted surface leak passed")
				}
				found := false
				for _, result := range report.Surfaces {
					if strings.HasPrefix(result.Surface, leak+"/") && result.Status == "FAIL" {
						found = true
					}
				}
				if !found {
					t.Fatal("wrong surface blamed", fmt.Sprint(report.Surfaces))
				}
			}
		})
	}
}

func TestRunUnreadableOrStaleNeverClean(t *testing.T) {
	plan, calls := runFixture(t, "", false)
	plan.Surfaces["logs/genaisketch"] = Target{File: filepath.Join(t.TempDir(), "missing")}
	report, err := Run(context.Background(), plan, time.Second)
	if err == nil || report.Passed || *calls != 0 {
		t.Fatal("unreadable surface sent canary or passed")
	}
	plan, calls = runFixture(t, "", true)
	report, err = Run(context.Background(), plan, time.Second)
	if err == nil || report.Passed || *calls != 1 {
		t.Fatal("silence passed")
	}
	for _, result := range report.Surfaces {
		if result.Status != "FAIL" {
			t.Fatal("stale output not failed", result)
		}
	}
}
