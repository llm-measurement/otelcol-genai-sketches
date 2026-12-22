// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package otelcolgenaisketches

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"maps"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func readAgentGatewayRecipe(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile("examples/integrations/agentgateway/gateway.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := yaml.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	return config
}

func TestAgentGatewayRecipeReasoningMapping(t *testing.T) {
	for _, path := range []string{"examples/integrations/agentgateway/collector.yaml", "examples/integrations/agentgateway/chart-values.yaml"} {
		t.Run(path, func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var config map[string]any
			if err := yaml.Unmarshal(data, &config); err != nil {
				t.Fatal(err)
			}
			connector, ok := config["connector"].(map[string]any)
			if !ok {
				connector = config["connectors"].(map[string]any)["genaisketch"].(map[string]any)
			}
			got := connector["weights"].(map[string]any)["reasoning_output_tokens_from"]
			want := []any{"gen_ai.usage.reasoning_tokens", "gen_ai.usage.reasoning.output_tokens"}
			if !reflect.DeepEqual(got, want) {
				t.Fatal("recipe must explicitly preserve native-first reasoning alias order", got)
			}
		})
	}
}

func TestAgentGatewayRecipeAccessLogPrivacy(t *testing.T) {
	config := readAgentGatewayRecipe(t)
	policy := config["frontendPolicies"].(map[string]any)["accessLog"].(map[string]any)
	var removed []string
	for _, name := range policy["remove"].([]any) {
		removed = append(removed, name.(string))
	}
	// These four fields are emitted by native 1.8.1 at info level. This is a
	// policy projection and mutation guard, not a substitute for native traffic.
	observed := map[string]string{"jwt.sub": "PRIVATE_USER", "agentgateway.user": "PRIVATE_USER",
		"agentgateway.group": "PRIVATE_GROUP", "agentgateway.session": "PRIVATE_SESSION", "method": "POST"}
	clean := func(remove []string) bool {
		fields := maps.Clone(observed)
		for _, key := range remove {
			delete(fields, key)
		}
		data, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return !bytes.Contains(data, []byte("PRIVATE_"))
	}
	if !clean(removed) {
		t.Fatal("native access-log identities are not all removed")
	}
	for key := range observed {
		if key == "method" {
			continue
		}
		if !slices.Contains(removed, key) {
			t.Fatalf("missing stdout removal %s", key)
		}
		mutant := slices.DeleteFunc(slices.Clone(removed), func(value string) bool { return value == key })
		if clean(mutant) {
			t.Fatalf("sentinel guard accepted mutation dropping removal %s", key)
		}
	}
	if _, exists := policy["add"]; exists {
		t.Fatal("private identity must not be restored to stdout")
	}
	database := policy["database"].(map[string]any)
	add := database["add"].(map[string]any)
	if database["llm"] != "metadata" || add["agentgateway.user"] != "jwt.sub" || add["agentgateway.group"] != "jwt.groups[0]" || add["agentgateway.session"] != "request.agent.session" || len(add) != 3 {
		t.Fatal("private database mapping lost verified user/group, resolved session or metadata-only scope")
	}
	runtime := config["config"].(map[string]any)
	standard := runtime["standardAttributes"].(map[string]any)
	tracing := runtime["tracing"].(map[string]any)["fields"].(map[string]any)["add"].(map[string]any)
	if standard["user"] != add["agentgateway.user"] || standard["group"] != add["agentgateway.group"] || tracing["user.id"] != standard["user"] || standard["session"] != `request.headers["agent-session-id"]` || tracing["session.id"] != standard["session"] {
		t.Fatal("database and tracing mappings drifted from the shared authority expressions")
	}
	route := config["binds"].([]any)[0].(map[string]any)["listeners"].([]any)[0].(map[string]any)["routes"].([]any)[0].(map[string]any)
	if route["policies"].(map[string]any)["jwtAuth"].(map[string]any)["mode"] != "strict" {
		t.Fatal("JWT subject is not authenticated by a strict policy")
	}
}

func TestAgentGatewayRecipeChartEgress(t *testing.T) {
	data, err := os.ReadFile("examples/integrations/agentgateway/chart-values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := yaml.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"egress": []any{map[string]any{
		"to": []any{map[string]any{
			"namespaceSelector": map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": "observability"}},
			"podSelector":       map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": "existing-collector"}},
		}},
		"ports": []any{map[string]any{"protocol": "TCP", "port": 4317}},
	}}}
	if !reflect.DeepEqual(config["networkPolicy"], want) || config["shadow"].(map[string]any)["endpoint"] != "existing-collector.observability.svc.cluster.local:4317" {
		t.Fatal("shadow backend must have an explicit least-privilege egress rule")
	}
}

func TestAgentGatewayRecipeNativeValidation(t *testing.T) {
	binary := os.Getenv("AGENTGATEWAY_BIN")
	if binary == "" {
		t.Skip("set AGENTGATEWAY_BIN for native --validate-only; no traffic or Docker")
	}
	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks, err := json.Marshal(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "recipe", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	if err != nil {
		t.Fatal(err)
	}
	jwksPath := filepath.Join(dir, "jwks.json")
	if err := os.WriteFile(jwksPath, jwks, 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("examples/integrations/agentgateway/gateway.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var config yaml.Node
	if err := yaml.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	changed := 0
	var visit func(*yaml.Node)
	visit = func(node *yaml.Node) {
		if node.Kind == yaml.MappingNode {
			for i := 0; i < len(node.Content); i += 2 {
				if node.Content[i].Value == "file" && node.Content[i+1].Value == "/evidence/jwks.json" {
					node.Content[i+1].Value = jwksPath
					changed++
				}
			}
		}
		for _, child := range node.Content {
			visit(child)
		}
	}
	visit(&config)
	if changed != 1 {
		t.Fatal("expected exactly one recipe JWKS file to adapt")
	}
	data, err = yaml.Marshal(&config)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "gateway.yaml")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--validate-only", "-f", path)
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+dir, "XDG_CACHE_HOME="+dir, "XDG_STATE_HOME="+dir)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("native recipe validation: %v\n%s", err, output)
	}
	t.Logf("native --validate-only passed with a fresh valid JWKS: %s", output)
}
