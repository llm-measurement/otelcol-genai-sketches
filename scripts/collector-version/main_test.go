// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestDistributionRuntimeDependencyPins(t *testing.T) {
	data, err := os.ReadFile("../../builder.yaml")
	if err != nil {
		t.Fatal(err)
	}
	first, err := distributionManifest(data, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := distributionManifest(data, "")
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("distribution metadata is not reproducible")
	}
	var manifest struct {
		Replaces []string `yaml:"replaces"`
	}
	if err := yaml.Unmarshal(first, &manifest); err != nil {
		t.Fatal(err)
	}
	version := func(dir, module string) string {
		t.Helper()
		cmd := exec.Command("go", "list", "-mod=readonly", "-m", "-json", module)
		cmd.Dir = dir
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("resolved dependency %s in %s: %v: %s", module, dir, err, data)
		}
		var resolved struct{ Version string }
		if err := json.Unmarshal(data, &resolved); err != nil || resolved.Version == "" {
			t.Fatalf("invalid resolved dependency %s: %v", module, err)
		}
		return resolved.Version
	}
	for _, module := range []string{"github.com/prometheus/common", "google.golang.org/grpc"} {
		want := module + " => " + module + " " + version("../..", module)
		found := false
		for _, replace := range manifest.Replaces {
			found = found || replace == want
		}
		if !found {
			t.Errorf("distribution must pin the root dependency: %s", want)
		}
	}
	// Runtime overrides leave the separate root tooling and test graph unchanged.
	for _, pin := range []string{
		"go.opentelemetry.io/collector/config/configgrpc => go.opentelemetry.io/collector/config/configgrpc v1.71.0",
		"go.opentelemetry.io/collector/config/confighttp => go.opentelemetry.io/collector/config/confighttp v1.71.0",
		"go.opentelemetry.io/collector/exporter/exporterhelper => go.opentelemetry.io/collector/exporter/exporterhelper v0.164.0",
		"golang.org/x/crypto => golang.org/x/crypto v0.59.0",
		"golang.org/x/net => golang.org/x/net v0.64.0",
	} {
		if !slices.Contains(manifest.Replaces, pin) {
			t.Errorf("distribution missing reviewed runtime override: %s", pin)
		}
	}
	const sketchkit = "github.com/llm-measurement/llm-sketchkit"
	if version("../..", sketchkit) != version("../../connector/genaisketchconnector", sketchkit) {
		t.Errorf("root and connector dependency differs: %s", sketchkit)
	}
}

func TestUpdateAllCollectorComponents(t *testing.T) {
	data, err := os.ReadFile("../../builder.yaml")
	if err != nil {
		t.Fatal(err)
	}
	version, err := os.ReadFile("../../otel.version")
	if err != nil {
		t.Fatal(err)
	}
	current := strings.TrimSpace(string(version))
	updated, err := updateManifest(data, "v0.999.0")
	if err != nil {
		t.Fatal(err)
	}
	var before, after map[string]any
	if err := yaml.Unmarshal(data, &before); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(updated, &after); err != nil {
		t.Fatal(err)
	}
	if before["dist"].(map[string]any)["otelcol_version"] != strings.TrimPrefix(current, "v") {
		t.Fatal("builder.yaml and otel.version disagree")
	}
	for _, section := range []string{"receivers", "processors", "extensions", "exporters"} {
		original := before[section].([]any)
		for i, entry := range after[section].([]any) {
			old := original[i].(map[string]any)["gomod"].(string)
			if !strings.HasSuffix(old, " "+current) {
				t.Fatalf("component version differs from otel.version: %s", old)
			}
			want := strings.TrimSuffix(old, current) + "v0.999.0"
			if got := entry.(map[string]any)["gomod"]; got != want {
				t.Fatalf("component = %v, want %s", got, want)
			}
		}
	}
	for _, preserved := range []string{
		"# SPDX-License-Identifier: Apache-2.0",
		"path: ./connector/genaisketchconnector",
		"genaisketchconnector v" + before["dist"].(map[string]any)["version"].(string),
	} {
		if !strings.Contains(string(updated), preserved) {
			t.Fatalf("update lost %q", preserved)
		}
	}
	if !reflect.DeepEqual(before["replaces"], after["replaces"]) {
		t.Fatal("update changed dependency replacements")
	}
}

func TestDistributionManifest(t *testing.T) {
	data, err := os.ReadFile("../../builder.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var original map[string]any
	if err := yaml.Unmarshal(data, &original); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"", "v0.3.0", "0.3.1-rc.2"} {
		t.Run(version, func(t *testing.T) {
			updated, err := distributionManifest(data, version)
			if err != nil {
				t.Fatal(err)
			}
			var manifest map[string]any
			if err := yaml.Unmarshal(updated, &manifest); err != nil {
				t.Fatal(err)
			}
			want := strings.TrimPrefix(version, "v")
			if want == "" {
				want = original["dist"].(map[string]any)["version"].(string)
			}
			if manifest["dist"].(map[string]any)["version"] != want {
				t.Fatal("distribution version was not updated")
			}
			connector := manifest["connectors"].([]any)[0].(map[string]any)
			if !strings.HasSuffix(connector["gomod"].(string), " v"+want) || connector["path"] != "./connector/genaisketchconnector" {
				t.Fatalf("connector metadata = %v", connector)
			}
			for _, section := range []string{"receivers", "processors", "exporters", "extensions", "replaces"} {
				if !reflect.DeepEqual(original[section], manifest[section]) {
					t.Fatalf("changed unrelated %s", section)
				}
			}
		})
	}
	for _, invalid := range []string{"latest", "0.3", "0.3.0\n", "0.3.0/evil"} {
		if _, err := distributionManifest(data, invalid); err == nil {
			t.Fatalf("accepted version %q", invalid)
		}
	}
	for _, invalid := range []string{"[", "{}", "dist: {version: 0.3.0}", "dist: {version: 0.3.0}\nconnectors: [bad]"} {
		if _, err := distributionManifest([]byte(invalid), ""); err == nil {
			t.Fatalf("accepted manifest %q", invalid)
		}
	}
}

func TestUpdatePreservesOtherModules(t *testing.T) {
	data := []byte(`dist: {otelcol_version: 0.160.0}
processors:
  - gomod: go.opentelemetry.io/collector/processor/newprocessor v0.160.0
  - gomod: go.opentelemetry.io/collector/processor/stableprocessor v1.2.0
  - gomod: example.com/external/processor v0.160.0
`)
	updated, err := updateManifest(data, "v0.161.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"newprocessor v0.161.0", "stableprocessor v1.2.0", "example.com/external/processor v0.160.0"} {
		if !strings.Contains(string(updated), want) {
			t.Fatalf("updated manifest missing %q", want)
		}
	}
}

func TestUpdateRejectsInvalidInput(t *testing.T) {
	for _, target := range []string{"latest", "v0.161.0-rc.1", "v1.0.0", "v0.1.0\n"} {
		if _, err := updateManifest(nil, target); err == nil {
			t.Fatalf("accepted target %q", target)
		}
	}
	for _, data := range []string{"[", "{}", "dist: {otelcol_version: 0.160.0}"} {
		if _, err := updateManifest([]byte(data), "v0.161.0"); err == nil {
			t.Fatalf("accepted manifest %q", data)
		}
	}
}

func TestReleaseChartVersion(t *testing.T) {
	data := []byte("version: 0.3.3\nappVersion: '0.3.1'\n")
	version, err := releaseChartVersion(data, "v0.3.1")
	if err != nil || version != "0.3.3" {
		t.Fatalf("independent chart version: %q, %v", version, err)
	}
	if got, err := releaseChartVersion([]byte("version: 0.3.4-rc.1\nappVersion: '0.3.2-rc.1'"), "v0.3.2-rc.1"); err != nil || got != "0.3.4-rc.1" {
		t.Fatalf("prerelease chart version: %q, %v", got, err)
	}
	for _, tag := range []string{"v0.3.0", "0.3.1", "v0.3.1-rc.1", "v0.3.1\n"} {
		if _, err := releaseChartVersion(data, tag); err == nil {
			t.Fatalf("accepted mismatched tag %q", tag)
		}
	}
	for _, bad := range []string{"[", "{}", "version: latest\nappVersion: '0.3.1'", "version: '0.3.3\nINJECT=x'\nappVersion: '0.3.1'"} {
		if _, err := releaseChartVersion([]byte(bad), "v0.3.1"); err == nil {
			t.Fatalf("accepted invalid chart metadata %q", bad)
		}
	}
}
