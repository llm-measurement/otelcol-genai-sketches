// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/summary"
	"testing"
)

func TestWitnessesRejectInvalidCountersAndAmbiguousSummaryKeys(t *testing.T) {
	for _, value := range []string{"NaN", "+Inf", "-Inf", "0"} {
		data := []byte("# TYPE gen_ai_sketch_requests_total counter\ngen_ai_sketch_requests_total{slice_value=\"probe\"} " + value + "\n")
		if observed, _ := metricWitness(data, "probe"); observed {
			t.Fatal("invalid request counter became a witness", value)
		}
	}
	one := summaryKey(summary.Envelope{ProducerID: "a:b", Epoch: "c", WindowStart: 1})
	two := summaryKey(summary.Envelope{ProducerID: "a", Epoch: "b:c", WindowStart: 1})
	if one == two {
		t.Fatal("structured summary identities collided")
	}
}

func TestUnknownStatusIsNeverReady(t *testing.T) {
	report := Report{Surfaces: []SurfaceResult{{Surface: "metrics", Status: "unknown"}}}
	if ready, _ := report.state(); ready {
		t.Fatal("unknown status became success")
	}
}
