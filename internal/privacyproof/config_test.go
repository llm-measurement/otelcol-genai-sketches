// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"strings"
	"testing"
)

const testConfig = `receivers:
  otlp: {}
connectors:
  genaisketch:
    summary_export:
      directory: /private/summaries
exporters:
  prometheus: {}
  otlp_http/backend: {}
service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [genaisketch, otlp_http/backend]
    metrics:
      receivers: [genaisketch]
      exporters: [prometheus]
`

func TestInventoryRequiresEveryConfiguredSurface(t *testing.T) {
	inventory, err := InventoryConfig([]byte(testConfig))
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory.Required) != 4 {
		t.Fatalf("surfaces=%+v", inventory)
	}
	plan := Plan{Config: "config.yaml", OTLPHTTP: Target{URL: "http://127.0.0.1:4318/v1/traces"}, QuietWindow: true, Surfaces: map[string]Target{}}
	for _, surface := range inventory.Required {
		target := Target{File: "capture"}
		if surface.Kind == "summaries" {
			target = Target{Directory: "summaries"}
		}
		plan.Surfaces[surface.ID] = target
	}
	if err := plan.Validate(inventory); err != nil {
		t.Fatal(err)
	}
	for _, surface := range inventory.Required {
		saved := plan.Surfaces[surface.ID]
		delete(plan.Surfaces, surface.ID)
		if plan.Validate(inventory) == nil {
			t.Fatal("missing surface accepted")
		}
		plan.Surfaces[surface.ID] = saved
	}
	plan.Surfaces["traces/forgotten"] = Target{File: "capture"}
	if plan.Validate(inventory) == nil {
		t.Fatal("extra binding hid missing exporter")
	}
	delete(plan.Surfaces, "traces/forgotten")
	plan.QuietWindow = false
	if plan.Validate(inventory) == nil {
		t.Fatal("unrelated traffic could prove summary freshness")
	}
}

func TestInventoryRejectsUnsupportedAndDuplicateConfig(t *testing.T) {
	for _, data := range []string{
		strings.Replace(testConfig, "prometheus", "otlp", -1),
		strings.Replace(testConfig, "    metrics:", "    logs:", 1),
		strings.Replace(testConfig, "  genaisketch:", "  genaisketch:\n  genaisketch:", 1),
		strings.Replace(testConfig, "[genaisketch, otlp_http/backend]", "[otlp_http/backend]", 1),
		"{}",
	} {
		if _, err := InventoryConfig([]byte(data)); err == nil {
			t.Fatal("incomplete config passed")
		}
	}
	data := strings.Replace(testConfig, "    summary_export:\n      directory: /private/summaries", "    topk: 0", 1)
	inventory, err := InventoryConfig([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory.Required) != 2 || len(inventory.Disabled) != 2 {
		t.Fatal("disabled surfaces not explicit", inventory)
	}
}

func TestInventoryDoesNotSkipASecondLogDestination(t *testing.T) {
	data := strings.Replace(testConfig, "service:\n", "service:\n  telemetry:\n    logs:\n      output_paths: [stdout, stderr]\n", 1)
	inventory, err := InventoryConfig([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, surface := range inventory.Required {
		if surface.Kind == "logs" {
			count++
		}
	}
	if count != 2 {
		t.Fatal("second top-k log writer disappeared", inventory)
	}
}

func TestInventoryDoesNotCertifyAnEmptyChecklist(t *testing.T) {
	data := `connectors:
  genaisketch:
    topk: 0
service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [genaisketch]
`
	if _, err := InventoryConfig([]byte(data)); err == nil {
		t.Fatal("no observed surface could yield PASS")
	}
}
