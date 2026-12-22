// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package genaisketchconnector

import (
	"context"
	"testing"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/connector"
)

func TestCollectorFactoryLifecycleCompatibility(t *testing.T) {
	setConnectorTestSecret(t)
	factory := NewFactory()
	cfg := factory.CreateDefaultConfig().(*Config)
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	sink := &captureMetrics{}
	conn, err := factory.CreateTracesToMetrics(context.Background(), connector.Settings{
		ID: component.NewID(factory.Type()), TelemetrySettings: componentTelemetry(),
		BuildInfo: component.BuildInfo{Version: "compatibility-test"},
	}, cfg, sink)
	if err != nil {
		t.Fatal(err)
	}
	if conn.Capabilities().MutatesData {
		t.Fatal("connector must not mutate shared traces")
	}
	if err := conn.Start(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := conn.ConsumeTraces(context.Background(), tracesWithGenAISpans(2)); err != nil {
		t.Fatal(err)
	}
	if len(sink.metrics) != 1 {
		t.Fatalf("metric batches = %d, want 1", len(sink.metrics))
	}
	if got := intMetricValue(t, sink.metrics[0], requestsMetricName, map[string]string{
		"slice": "by_model", "slice_value": "gen_ai.request.model=test-model", "overflow": "false",
	}); got != 2 {
		t.Fatalf("request count = %d, want 2", got)
	}
}
