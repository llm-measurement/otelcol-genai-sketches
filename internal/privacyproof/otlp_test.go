// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestOTLPJSONUsesHexAndReadsTheWholeCopy(t *testing.T) {
	probe, err := NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	data, err := MarshalTraceJSON(probe.Request())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(hex.EncodeToString(probe.TraceID))) {
		t.Fatal("OTLP traceId is not hex")
	}
	decoded, err := parseTraceJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded.ResourceSpans[0].ScopeSpans[0].Spans[0].TraceId, probe.TraceID) {
		t.Fatal("traceId changed")
	}
	if _, err := witness("traces", evidence{bodies: [][]byte{append(data, []byte("\nnot json")...)}}, evidence{}, probe, 0); err == nil {
		t.Fatal("valid first record concealed unreadable trailing evidence")
	}
	encoded := []byte(`{"bytesValue":"` + "RkFLRV9VU0VS" + `"}`)
	if Scan(encoded, []string{"FAKE_USER"}) == nil {
		t.Fatal("OTLP bytesValue concealed canary")
	}
}
