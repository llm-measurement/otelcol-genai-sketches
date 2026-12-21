// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llm-measurement/otelcol-genai-sketches/internal/privacyproof"
)

type unavailableWriter struct{}

func (unavailableWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestCLIRejectsUnreadableAndUnknownPlans(t *testing.T) {
	for _, content := range []string{`{"unknown":"private-canary"}`, `{} {}`, `{"config":"missing","quiet_window":true}`} {
		path := filepath.Join(t.TempDir(), "plan.json")
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		var out, diagnostic bytes.Buffer
		if run([]string{"--plan", path}, &out, &diagnostic) == 0 {
			t.Fatal("invalid plan passed")
		}
		if !strings.Contains(diagnostic.String(), "FAIL") || strings.Contains(out.String()+diagnostic.String(), "private-canary") {
			t.Fatal("failure missing or private content disclosed")
		}
	}
	for _, jsonOutput := range []bool{false, true} {
		if writeReport(unavailableWriter{}, privacyproof.Report{}, jsonOutput) == nil {
			t.Fatal("missing receipt output accepted")
		}
	}
}
