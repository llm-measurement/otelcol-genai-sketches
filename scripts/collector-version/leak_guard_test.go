// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func readLeakGuard(t *testing.T, workflow string) string {
	t.Helper()
	data, err := os.ReadFile("../../.github/workflows/" + workflow)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Jobs map[string]struct {
			Steps []pipelineStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	var guards []string
	for _, job := range document.Jobs {
		for _, step := range job.Steps {
			if step.Name == "Repository leak guard" {
				guards = append(guards, step.Run)
			}
		}
	}
	if len(guards) != 1 || strings.TrimSpace(guards[0]) == "" {
		t.Fatal("expected exactly one nonempty repository leak guard")
	}
	return guards[0]
}

func leakGuardRepository(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	writePipelineFile(t, filepath.Join(dir, "fixture.txt"), []byte(content+"\n"))
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "--", "fixture.txt"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if err := cmd.Run(); err != nil {
			t.Fatalf("fixture repository setup failed: %v", err)
		}
	}
	return dir
}

func checkLeakGuard(t *testing.T, dir, script, diagnostic string) {
	t.Helper()
	cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", script)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if diagnostic == "" {
		if err != nil || len(output) != 0 {
			t.Fatal("guard rejected clean content or emitted unexpected output")
		}
		return
	}
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 {
		t.Fatal("guard did not explicitly reject unsafe content or a failed scan")
	}
	if string(output) != diagnostic+"\n" {
		t.Fatal("guard did not emit only the expected value-free diagnostic")
	}
}

func TestRepositoryLeakGuard(t *testing.T) {
	marker := "Repository leak guard found a machine path or credential marker."
	demo := "Repository leak guard found a demo secret assignment."
	// Assemble synthetic markers so the test source does not trip the repository scan.
	cases := []struct {
		name, content, diagnostic string
	}{
		{"clean", "ordinary source text", ""},
		{"route", "GET /users/{username}", ""},
		{"machine-path", "/" + "Users" + "/synthetic/source.go", marker},
		{"pat", "github_" + "pat_SYNTHETIC", marker},
		{"private-key", "-----BEGIN " + "PRIVATE KEY-----", marker},
		{"rsa-key", "-----BEGIN RSA " + "PRIVATE KEY-----", marker},
		{"ec-key", "-----BEGIN EC " + "PRIVATE KEY-----", marker},
		{"openssh-key", "-----BEGIN OPENSSH " + "PRIVATE KEY-----", marker},
		{"demo-equals", "GENAI_SKETCH_SECRET=" + "demo-" + "secret-change-me", demo},
		{"demo-colon", "GENAI_SKETCH_SECRET: " + "demo-" + "secret-change-me", demo},
		{"dev-equals", "GENAI_SKETCH_SECRET=" + "dev-" + "secret-change-me", demo},
		{"dev-colon", "GENAI_SKETCH_SECRET: " + "dev-" + "secret-change-me", demo},
	}
	for _, workflow := range []string{"ci.yml", "release.yml"} {
		script := readLeakGuard(t, workflow)
		for _, tc := range cases {
			t.Run(workflow+"/"+tc.name, func(t *testing.T) {
				checkLeakGuard(t, leakGuardRepository(t, tc.content), script, tc.diagnostic)
			})
		}
	}
}

func TestRepositoryLeakGuardScanFailure(t *testing.T) {
	for _, workflow := range []string{"ci.yml", "release.yml"} {
		script := readLeakGuard(t, workflow)
		for _, scan := range []string{"first", "second", "pipeline"} {
			t.Run(workflow+"/"+scan, func(t *testing.T) {
				stub := "git() { printf 'synthetic failure detail\\n' >&2; return 2; }\n"
				if scan == "second" {
					stub = `git() {
  if [[ "$*" == *GENAI_SKETCH_SECRET* ]]; then
    printf 'synthetic failure detail\n' >&2
    return 2
  fi
  command git "$@"
}
`
				}
				if scan == "pipeline" {
					stub = "git() { (printf 'synthetic failure detail\\n'; exit 2) | cat; }\n"
				}
				checkLeakGuard(t, leakGuardRepository(t, "clean"), stub+script, "Repository leak guard scan failed.")
			})
		}
		t.Run(workflow+"/not-a-repository", func(t *testing.T) {
			checkLeakGuard(t, t.TempDir(), script, "Repository leak guard scan failed.")
		})
	}
}
