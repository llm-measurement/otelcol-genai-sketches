// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
)

func reviewFinalProbe(t *testing.T, path string, transform func([]byte, string) []byte) (Report, error) {
	t.Helper()
	plan, calls := runFixture(t, "", false)
	origin := strings.TrimSuffix(plan.OTLPHTTP.URL, "/v1/traces")
	u, _ := url.Parse(origin)
	proxy := httputil.NewSingleHostReverseProxy(u)
	var mu sync.Mutex
	var user string
	proxy.ModifyResponse = func(r *http.Response) error {
		if r.Request.URL.Path != path {
			return nil
		}
		data, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || len(data) == 0 {
			r.Body = io.NopCloser(bytes.NewReader(data))
			return err
		}
		mu.Lock()
		data = transform(data, user)
		mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(data))
		r.ContentLength = int64(len(data))
		r.Header.Del("Content-Length")
		return nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			data, _ := io.ReadAll(r.Body)
			r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(data))
			req, err := parseTraceJSON(data)
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			mu.Lock()
			for _, attr := range req.ResourceSpans[0].ScopeSpans[0].Spans[0].Attributes {
				if attr.Key == "user.id" {
					user = attr.Value.GetStringValue()
				}
			}
			mu.Unlock()
		}
		proxy.ServeHTTP(w, r)
	}))
	defer srv.Close()
	plan.OTLPHTTP.URL = strings.Replace(plan.OTLPHTTP.URL, origin, srv.URL, 1)
	for id, target := range plan.Surfaces {
		target.URL = strings.Replace(target.URL, origin, srv.URL, 1)
		plan.Surfaces[id] = target
	}
	var report Report
	var err error
	if binary := os.Getenv("REVIEW_CLI"); binary != "" {
		data, _ := json.Marshal(plan)
		path := filepath.Join(t.TempDir(), "plan.json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "--plan", path, "--wait", "1s", "--json")
		var out, diagnostic bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diagnostic
		err = cmd.Run()
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
			t.Fatalf("CLI report: %v; stderr=%s", decodeErr, diagnostic.String())
		}
		t.Logf("CLI stderr: %s", strings.TrimSpace(diagnostic.String()))
	} else {
		report, err = Run(context.Background(), plan, time.Second)
	}
	if *calls != 1 {
		t.Fatalf("expected exactly one POST, got %d", *calls)
	}
	return report, err
}

func TestReviewFinalFixedControls(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		report, err := reviewFinalProbe(t, "/traces", func(data []byte, _ string) []byte { return data })
		if err != nil || !report.Passed {
			t.Fatalf("clean final fixture failed: %+v %v", report, err)
		}
	})
	t.Run("bytesValue", func(t *testing.T) {
		report, err := reviewFinalProbe(t, "/traces", func(data []byte, user string) []byte {
			req, err := parseTraceJSON(data)
			if err != nil {
				t.Fatal(err)
			}
			req.ResourceSpans[0].ScopeSpans[0].Spans[0].Attributes = []*commonpb.KeyValue{{Key: "user.id", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: []byte(user)}}}}
			encoded, err := MarshalTraceJSON(req)
			if err != nil {
				t.Fatal(err)
			}
			return encoded
		})
		if err == nil || report.Passed {
			t.Fatal("bytesValue fix regressed")
		}
	})
	t.Run("incomplete_trace_tail", func(t *testing.T) {
		report, err := reviewFinalProbe(t, "/traces", func(data []byte, user string) []byte {
			return append(data, []byte("\n"+`{"private":"`+strings.Replace(user, "F", `\u0046`, 1))...)
		})
		if err == nil || report.Passed {
			t.Fatal("complete trace parse fix regressed")
		}
	})
}

func TestReviewFinalFalsePassWhitespacePayload(t *testing.T) {
	for _, whitespace := range []string{"", " ", "\n"} {
		t.Run(base64.StdEncoding.EncodeToString([]byte(whitespace)), func(t *testing.T) {
			report, err := reviewFinalProbe(t, "/logs", func(data []byte, user string) []byte {
				var entry map[string]any
				if err := json.Unmarshal(data, &entry); err != nil {
					t.Fatal(err)
				}
				var payload map[string]any
				if err := json.Unmarshal([]byte(entry["payload_json"].(string)), &payload); err != nil {
					t.Fatal(err)
				}
				payload["sketches"] = map[string]any{"top_users": map[string]string{"data": base64.StdEncoding.EncodeToString([]byte(user))}}
				nested, _ := json.Marshal(payload)
				entry["payload_json"] = whitespace + string(nested)
				encoded, _ := json.Marshal(entry)
				return append(encoded, '\n')
			})
			if err == nil || report.Passed {
				t.Fatal("whitespace hid a decoded canary")
			}
		})
	}
}

func TestReviewFinalFalsePassIncompleteLogTail(t *testing.T) {
	report, err := reviewFinalProbe(t, "/logs", func(data []byte, user string) []byte {
		return append(data, []byte(`{"private":"`+strings.Replace(user, "F", `\u0046`, 1))...)
	})
	if err == nil || report.Passed {
		t.Fatal("incomplete escaped-canary log tail passed")
	}
}

func TestReviewFinalFIFOIgnoresDeadline(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "config.yaml")
	if err := syscall.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	go func() {
		_, err := Run(ctx, Plan{Config: pipe}, time.Second)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Fatal("FIFO not rejected", err)
		}
	case <-time.After(1250 * time.Millisecond):
		f, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			_ = f.Close()
		}
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		t.Fatal("FIFO open exceeded the deadline")
	}
}

func reviewFinalEncodedPayload(depth int) []byte {
	data := []byte("safe")
	for i := 0; i < depth; i++ {
		data = []byte(`{"data":"` + base64.StdEncoding.EncodeToString(data) + `"}`)
	}
	return data
}

func TestReviewFinalResourceChild(t *testing.T) {
	if os.Getenv("REVIEW_SCAN_CHILD") != "1" {
		return
	}
	if err := Scan(reviewFinalEncodedPayload(24), []string{"FAKE_USER_NOT_PRESENT"}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewFinalResourceBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestReviewFinalResourceChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), "REVIEW_SCAN_CHILD=1", "GOMAXPROCS=4")
	err := cmd.Run()
	if ctx.Err() != nil || err != nil {
		t.Fatalf("scanner exceeded the bounded subprocess budget: %v", err)
	}
	t.Logf("scanned %d bytes with 24 base64 wrappers within budget", len(reviewFinalEncodedPayload(24)))
}
