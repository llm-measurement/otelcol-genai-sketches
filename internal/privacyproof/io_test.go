// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReadersFailLoudly(t *testing.T) {
	for _, raw := range []string{"http://example.invalid/data", "https://name:secret@example.invalid/data", "file:///tmp/data", "http://127.0.0.1:123/x#fragment"} {
		if checkURL(raw) == nil {
			t.Fatal("unsafe URL allowed")
		}
	}
	for _, raw := range []string{"https://example.invalid/data", "http://127.0.0.1:4318/v1/traces", "http://[::1]:4318/v1/traces"} {
		if err := checkURL(raw); err != nil {
			t.Fatal(err)
		}
	}
	client := httpClient()
	defer client.CloseIdleConnections()
	var reached atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1); _, _ = w.Write([]byte("private")) }))
	defer destination.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, http.StatusFound) }))
	defer redirect.Close()
	if _, err := request(context.Background(), client, http.MethodGet, Target{URL: redirect.URL}, nil); err == nil || reached.Load() != 0 {
		t.Fatal("redirect followed")
	}
	failure := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer failure.Close()
	if _, err := request(context.Background(), client, http.MethodGet, Target{URL: failure.URL}, nil); err == nil {
		t.Fatal("403 looked clean")
	}
	path := filepath.Join(t.TempDir(), "headers.json")
	if err := os.WriteFile(path, []byte(`{"Authorization":"Bearer actual-secret-not-printed"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := headers(path); err == nil {
		t.Fatal("public credentials file accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := headers(path); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(path, 1); err == nil || strings.Contains(err.Error(), "actual-secret") {
		t.Fatal("bad limit or secret in error")
	}
	if _, err := ReadFile(filepath.Dir(path), 100); err == nil {
		t.Fatal("directory accepted as file")
	}
}

func TestPartialAckNeverPasses(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"partialSuccess":{"rejectedSpans":"1","errorMessage":"private diagnostic"}}`))
	}))
	defer server.Close()
	probe, err := NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	client := httpClient()
	defer client.CloseIdleConnections()
	err = send(context.Background(), client, Target{URL: server.URL}, probe)
	if err == nil || calls.Load() != 1 || strings.Contains(err.Error(), "private diagnostic") {
		t.Fatal("partial ack accepted, retried, or dumped")
	}
}
