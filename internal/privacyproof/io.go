// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	tracecollectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

func ReadFile(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("file cannot be opened")
	}
	defer f.Close()
	// This is a read-only descriptor: close cannot change the bytes read.
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("evidence must be a regular file")
	}
	return readBounded(f, limit)
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, errors.New("evidence cannot be read")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("evidence exceeds read limit")
	}
	return data, nil
}

func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("invalid endpoint URL")
	}
	if u.Scheme == "https" {
		return nil
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())) {
		return nil
	}
	return errors.New("remote endpoints require HTTPS")
}

func httpClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect refused") }}
}

func headers(path string) (map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("headers file must be private (0600 or stricter)")
	}
	data, err := ReadFile(path, 64<<10)
	if err != nil {
		return nil, err
	}
	var values map[string]string
	if json.Unmarshal(data, &values) != nil || len(values) == 0 || len(values) > 32 {
		return nil, errors.New("invalid headers file")
	}
	for key, value := range values {
		if key == "" || strings.ContainsAny(key+value, "\r\n") || strings.EqualFold(key, "Host") || strings.EqualFold(key, "Content-Type") {
			return nil, errors.New("invalid header")
		}
	}
	return values, nil
}

func request(ctx context.Context, client *http.Client, method string, target Target, body []byte) ([]byte, error) {
	if err := checkURL(target.URL); err != nil {
		return nil, err
	}
	values, err := headers(target.HeadersFile)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, method, target.URL, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("cannot create HTTP request")
	}
	for key, value := range values {
		r.Header.Set(key, value)
	}
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(r)
	if err != nil {
		return nil, errors.New("HTTP request failed (TLS, timeout or redirect)")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("HTTP endpoint returned a non-200 status")
	}
	return readBounded(response.Body, MaxSurfaceBytes)
}

func send(ctx context.Context, client *http.Client, target Target, probe Probe) error {
	data, err := MarshalTraceJSON(probe.Request())
	if err != nil {
		return errors.New("cannot encode probe")
	}
	response, err := request(ctx, client, http.MethodPost, target, data)
	if err != nil {
		return err
	}
	var result tracecollectorpb.ExportTraceServiceResponse
	if protojson.Unmarshal(response, &result) != nil {
		return errors.New("invalid OTLP/HTTP acknowledgement")
	}
	if result.PartialSuccess != nil && (result.PartialSuccess.RejectedSpans != 0 || result.PartialSuccess.ErrorMessage != "") {
		return errors.New("collector did not fully accept the canary")
	}
	return nil
}

func sendProbe(ctx context.Context, client *http.Client, plan Plan, probe Probe) error {
	if plan.OTLPHTTP.URL != "" {
		return send(ctx, client, plan.OTLPHTTP, probe)
	}
	return sendGRPC(ctx, plan.OTLPGRPC, probe)
}
