//go:build integration

// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package integration

import (
	"debug/buildinfo"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/semver"
)

func TestCollectorUpgradeRuntimeModules(t *testing.T) {
	binary := filepath.Join(repoRoot(t), "dist", "otelcol-genai-sketches")
	requireExecutable(t, binary)
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if info.GoVersion != "go1.26.12" {
		t.Errorf("toolchain = %s, want go1.26.12", info.GoVersion)
	}
	versions := map[string]string{}
	for _, dep := range info.Deps {
		versions[dep.Path] = dep.Version
		if strings.HasPrefix(dep.Path, "go.opentelemetry.io/collector/") {
			if dep.Version != "v0.167.0" && dep.Version != "v1.73.0" {
				t.Errorf("mixed Collector release: %s %s", dep.Path, dep.Version)
			}
		}
		if strings.HasPrefix(dep.Path, "github.com/open-telemetry/opentelemetry-collector-contrib/") && dep.Version != "v0.167.0" {
			t.Errorf("mixed Contrib release: %s %s", dep.Path, dep.Version)
		}
		if dep.Replace != nil && !strings.HasPrefix(dep.Path, "github.com/llm-measurement/otelcol-genai-sketches/") {
			t.Errorf("unexpected runtime override: %s => %s %s", dep.Path, dep.Replace.Path, dep.Replace.Version)
		}
	}
	for module, want := range map[string]string{
		"github.com/open-telemetry/opentelemetry-collector-contrib/processor/redactionprocessor": "v0.167.0",
		"go.opentelemetry.io/collector/receiver/otlpreceiver":                                    "v1.73.0",
		"go.opentelemetry.io/collector/connector":                                                "v0.167.0",
		"go.opentelemetry.io/collector/confmap":                                                  "v1.73.0",
		"go.opentelemetry.io/collector/pdata":                                                    "v1.73.0",
		"go.opentelemetry.io/collector/config/configgrpc":                                        "v1.73.0",
		"go.opentelemetry.io/collector/config/confighttp":                                        "v1.73.0",
		"go.opentelemetry.io/collector/exporter/exporterhelper":                                  "v0.167.0",
	} {
		if got := versions[module]; got != want {
			t.Errorf("%s = %s, want %s", module, got, want)
		}
	}
	// These floors replace the former security replacements without downgrading
	// the newer requirements supplied by the matching upstream release.
	floors := map[string]string{
		"github.com/klauspost/compress": "v1.20.2",
		"github.com/prometheus/common":  "v0.73.1",
		"google.golang.org/grpc":        "v1.85.0",
		"golang.org/x/crypto":           "v0.59.0",
		"golang.org/x/net":              "v0.64.0",
	}
	for _, suffix := range []string{"", "/trace", "/metric", "/log", "/sdk", "/sdk/metric", "/sdk/log"} {
		floors["go.opentelemetry.io/otel"+suffix] = "v1.47.0"
	}
	for module, floor := range floors {
		if got := versions[module]; !semver.IsValid(got) || semver.Compare(got, floor) < 0 {
			t.Errorf("%s = %s, below security floor %s", module, got, floor)
		}
	}
}
