// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package otelcolgenaisketches

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestExampleAppLineBudget(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("examples", "app", "app.py"))
	if err != nil {
		t.Fatalf("read example app: %v", err)
	}
	lines := strings.Count(string(data), "\n")
	if len(data) > 0 && data[len(data)-1] != '\n' {
		lines++
	}
	if lines > 150 {
		t.Fatalf("example app has %d lines, want <= 150", lines)
	}
}

func TestIntegrationRecipeReleasePins(t *testing.T) {
	const image = "ghcr.io/llm-measurement/otelcol-genai-sketches@sha256:fa91eaa7f4726254d33fa6256dbae2d548474c4065c2283cd603140c1c608895"
	const chart = "oci://ghcr.io/llm-measurement/charts/otelcol-genai-sketches@sha256:6984159fe1036f5961e28ae2761b5467ee7648378df5feb492175e704b20992b"
	const installer = "https://raw.githubusercontent.com/llm-measurement/fleetdiff/v0.15.0/scripts/install.sh"
	const installerSHA = "60a981c2b729d6f42e2c85ffb7b47cd3fc25fc930a12940038ff21d0047a77c6"
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	base := "examples/integrations/agentgateway/compose.yaml"
	for _, recipe := range []struct {
		name     string
		files    []string
		services []string
	}{
		{"agentgateway", []string{base}, []string{"collector"}},
		{"envoy-ai-gateway", []string{base, "examples/integrations/envoy-ai-gateway/compose.yaml"}, []string{"collector"}},
		{"coding-agents", []string{"examples/integrations/coding-agents/compose.yaml"}, []string{"cli", "chat"}},
		{"genai-normalizer", []string{"examples/integrations/genai-normalizer/compose.yaml"}, []string{"sketches"}},
		{"provider-trial-held", []string{"examples/integrations/litellm/provider-trial/compose.yaml"}, []string{"collector"}},
	} {
		t.Run(recipe.name, func(t *testing.T) {
			images := map[string]string{}
			// Resolve YAML anchors and the Envoy overlay without starting Compose.
			for _, path := range recipe.files {
				var compose struct {
					Services map[string]struct{ Image string }
				}
				if err := yaml.Unmarshal(read(path), &compose); err != nil {
					t.Fatal(err)
				}
				for name, service := range compose.Services {
					if service.Image != "" {
						images[name] = service.Image
					}
				}
			}
			for _, service := range recipe.services {
				if images[service] != image {
					t.Errorf("%s must use the reviewed Collector v0.9.0 security-fix digest, got %q", service, images[service])
				}
			}
			if recipe.name == "agentgateway" && images["gateway"] != "ghcr.io/agentgateway/agentgateway@sha256:d6298255637ec9712b02287d7eb097dc419dd2093b0946567714b51838b9b695" {
				t.Error("agentgateway must use the reviewed v1.8.1 image index")
			}
		})
	}
	var sidecars []struct{ Image string }
	if err := yaml.Unmarshal(read("deploy/kubernetes/sidecar/sidecar-container.yaml"), &sidecars); err != nil {
		t.Fatal(err)
	}
	if len(sidecars) != 1 || sidecars[0].Image != image {
		t.Error("sidecar recipe must use the reviewed Collector security-fix digest")
	}
	var study struct {
		Collector struct{ Version, Image string }
	}
	if err := json.Unmarshal(read("examples/gateway-accounting/images.json"), &study); err != nil {
		t.Fatal(err)
	}
	if study.Collector.Version != "0.9.0" || study.Collector.Image != image {
		t.Error("gateway-accounting capture collector must use the reviewed release")
	}
	var trial struct {
		Version string `json:"collector_version"`
		Image   string `json:"collector_image"`
	}
	if err := json.Unmarshal(read("examples/integrations/litellm/provider-trial/manifest.json"), &trial); err != nil {
		t.Fatal(err)
	}
	if trial.Version != "0.9.0" || trial.Image != image {
		t.Error("held provider-trial manifest must match its refreshed Collector image")
	}
	summaryRunner := string(read("deploy/kubernetes/summary-export/check.py"))
	for _, want := range []string{`IMAGE = "` + image + `"`, `b"fleetdiff v0.15.0 "`, `b"version 0.9.0"`} {
		if !strings.Contains(summaryRunner, want) {
			t.Errorf("Kubernetes summary runner is missing refreshed pin %q", want)
		}
	}
	var values struct{ Image struct{ Tag, Digest string } }
	if err := yaml.Unmarshal(read("examples/integrations/agentgateway/chart-values.yaml"), &values); err != nil {
		t.Fatal(err)
	}
	if values.Image.Tag != "0.9.0" || !strings.HasSuffix(image, "@"+values.Image.Digest) {
		t.Fatal("Helm recipe must use the same reviewed Collector v0.9.0 image")
	}
	for _, path := range []string{"examples/integrations/agentgateway/check.py", "examples/integrations/coding-agents/run.py"} {
		code := string(read(path))
		if !strings.Contains(code, `startswith("fleetdiff v0.15.0 ")`) || !strings.Contains(code, `"version 0.9.0" in`) {
			t.Errorf("%s must enforce the refreshed reader and Collector versions", path)
		}
	}
	for _, path := range []string{"examples/integrations/agentgateway/README.md", "examples/integrations/coding-agents/README.md"} {
		doc := string(read(path))
		for _, want := range []string{installer, installerSHA, "sh .cache/install-fleetdiff.sh v0.15.0 .cache/fleetdiff-recipe"} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s is missing refreshed installer pin %q", path, want)
			}
		}
	}
	if !strings.Contains(string(read("examples/integrations/agentgateway/README.md")), chart) {
		t.Error("gateway recipe must render the reviewed stable chart 0.9.0 digest")
	}
}

func TestExampleNetworkBoundaries(t *testing.T) {
	readYAML := func(path string) map[string]any {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var config map[string]any
		if err := yaml.Unmarshal(data, &config); err != nil {
			t.Fatal(err)
		}
		return config
	}
	compose := readYAML("examples/compose.yaml")
	if compose["name"] != "otelcol-genai-sketches-demo" {
		t.Fatal("demo must have an explicit project name")
	}
	for name, raw := range compose["services"].(map[string]any) {
		service := raw.(map[string]any)
		ports, _ := service["ports"].([]any)
		for _, port := range ports {
			if !strings.HasPrefix(port.(string), "127.0.0.1:") {
				t.Fatalf("%s publishes a non-loopback port: %s", name, port)
			}
		}
	}
	for path, host := range map[string]string{
		"examples/integrations/litellm/collector.yaml":           "127.0.0.1",
		"examples/integrations/litellm/collector-container.yaml": "0.0.0.0",
	} {
		config := readYAML(path)
		receivers := config["receivers"].(map[string]any)
		otlp := receivers["otlp"].(map[string]any)
		http := otlp["protocols"].(map[string]any)["http"].(map[string]any)
		prom := config["exporters"].(map[string]any)["prometheus"].(map[string]any)
		if http["endpoint"] != host+":4318" || prom["endpoint"] != host+":8889" {
			t.Fatalf("unexpected endpoints in %s", path)
		}
	}
}

func TestHelmTopKKeys(t *testing.T) {
	helm := os.Getenv("HELM")
	if helm == "" {
		var err error
		helm, err = exec.LookPath("helm")
		if err != nil {
			t.Skip("Helm is optional; set HELM or run make helm-check")
		}
	}
	for _, test := range []struct {
		name, keys string
		valid      bool
	}{
		{"default", "", true},
		{"empty", "[]", true},
		{"selected", `[{"field":"prompt_key"},{"field":"user_key"},{"field":"session_key","weight":"requests"}]`, true},
		{"bad-weight", `[{"field":"session_key","weight":"bytes"}]`, false},
		{"missing-field", `[{"weight":"tokens"}]`, false},
		{"too-many", `[{"field":"a"},{"field":"b"},{"field":"c"},{"field":"d"},{"field":"e"}]`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := []string{"template", "test", "deploy/helm/otelcol-genai-sketches", "--show-only", "templates/configmap.yaml"}
			if test.keys != "" {
				args = append(args, "--set-json", "connector.topKKeys="+test.keys)
			}
			output, err := exec.Command(helm, args...).CombinedOutput()
			if !test.valid {
				if err == nil {
					t.Fatal("invalid keys passed chart schema validation")
				}
				return
			}
			if err != nil {
				t.Fatalf("helm: %v\n%s", err, output)
			}
			var configMap struct {
				Data map[string]string `yaml:"data"`
			}
			if err := yaml.Unmarshal(output, &configMap); err != nil {
				t.Fatal(err)
			}
			var config struct {
				Connectors map[string]map[string]any `yaml:"connectors"`
			}
			if err := yaml.Unmarshal([]byte(configMap.Data["collector.yaml"]), &config); err != nil {
				t.Fatal(err)
			}
			keys, present := config.Connectors["genaisketch"]["topk_keys"]
			if test.name != "selected" {
				if present {
					t.Fatal("default must omit topk_keys")
				}
				return
			}
			entries := keys.([]any)
			if len(entries) != 3 || entries[2].(map[string]any)["weight"] != "requests" {
				t.Fatalf("keys were not passed through: %v", keys)
			}
		})
	}
}

func TestExampleStackArtifactsExist(t *testing.T) {
	for _, path := range []string{
		filepath.Join("examples", "compose.yaml"),
		filepath.Join("examples", "collector", "config.yaml"),
		filepath.Join("packaging", "docker", "Dockerfile"),
		filepath.Join("examples", "prometheus", "prometheus.yml"),
		filepath.Join("examples", "grafana", "dashboards", "genai-sketches.json"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing example artifact %s: %v", path, err)
		}
	}
}
