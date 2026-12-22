// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package main

import (
	"os"
	"strings"
	"testing"
)

func TestSupportedDistrolessRuntimePin(t *testing.T) {
	data, err := os.ReadFile("../../packaging/docker/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	const pin = "ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5"
	if strings.Count(string(data), pin+"\n") != 1 {
		t.Fatal("runtime must use the reviewed, supported distroless digest")
	}
	if !strings.Contains(string(data), "FROM ${RUNTIME_IMAGE}\n") || !strings.Contains(string(data), "USER 65532:65532\n") {
		t.Fatal("runtime base or nonroot user changed")
	}
}

func TestDockerBuildIncludesLocalConverter(t *testing.T) {
	data, err := os.ReadFile("../../packaging/docker/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"COPY converter/otlphttpkeepaliveconverter/go.mod converter/otlphttpkeepaliveconverter/go.sum ./converter/otlphttpkeepaliveconverter/",
		"COPY converter/otlphttpkeepaliveconverter/*.go ./converter/otlphttpkeepaliveconverter/",
		"COPY converter/otlphttpkeepaliveconverter/LICENSE ./converter/otlphttpkeepaliveconverter/LICENSE",
	} {
		if !strings.Contains(string(data), line+"\n") {
			t.Errorf("Docker build context is missing %q", line)
		}
	}
}
