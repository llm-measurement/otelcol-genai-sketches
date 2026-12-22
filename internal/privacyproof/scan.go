// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/netip"

	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/bloom"
	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/frequentitems"
	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/hllpp"
	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/minhash"
)

const MaxSurfaceBytes = 16 << 20
const maxDecodedBytes = 64 << 20
const maxScanNodes = 250000
const maxScanDepth = 64

// Scan composes the raw, JSON-escaped and decoded-sketch sentinel checks used by
// the integration suite. Errors deliberately contain neither values nor data.
func Scan(data []byte, forbidden []string) error {
	return ScanBodies(context.Background(), [][]byte{data}, forbidden)
}

// ScanBodies shares cancellation and work limits across an export's documents.
func ScanBodies(ctx context.Context, bodies [][]byte, forbidden []string) error {
	if len(forbidden) == 0 || len(forbidden) > 64 {
		return errors.New("expected 1 to 64 canaries")
	}
	s := scanner{ctx: ctx, remaining: maxDecodedBytes}
	for _, value := range forbidden {
		if value == "" || len(value) > 1024 {
			return errors.New("invalid canary")
		}
		escaped, err := json.Marshal(value)
		if err != nil {
			return errors.New("invalid canary")
		}
		s.needles = append(s.needles, []byte(value), escaped[1:len(escaped)-1])
	}
	for _, body := range bodies {
		if err := s.scan(body, 0); err != nil {
			return err
		}
	}
	return nil
}

type scanner struct {
	ctx       context.Context
	remaining int
	nodes     int
	needles   [][]byte
}

func (s *scanner) check(data []byte, depth int) error {
	if s.ctx.Err() != nil {
		return errors.New("scan cancelled")
	}
	if depth > maxScanDepth || len(data) > MaxSurfaceBytes {
		return errors.New("surface exceeds scan size or depth limit")
	}
	s.remaining -= len(data)
	if s.remaining < 0 {
		return errors.New("decoded evidence exceeds work limit")
	}
	for _, needle := range s.needles {
		if bytes.Contains(data, needle) {
			return errors.New("raw or decoded canary found")
		}
	}
	return nil
}

func (s *scanner) scan(data []byte, depth int) error {
	if err := s.check(data, depth); err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil
	}
	if jsonStart(trimmed) {
		return s.documents(trimmed, depth)
	}
	// Console logs prefix structured JSON with a timestamp/message. Prometheus
	// label maps are not JSON and are validated separately by the metric parser.
	lines := bufio.NewScanner(bytes.NewReader(data))
	lines.Buffer(make([]byte, 4096), MaxSurfaceBytes)
	for lines.Scan() {
		if suffix, ok := consoleJSON(lines.Bytes()); ok {
			if err := s.documents(suffix, depth); err != nil {
				return err
			}
		}
	}
	if lines.Err() != nil {
		return errors.New("unreadable scan line")
	}
	return nil
}

func (s *scanner) documents(data []byte, depth int) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	for {
		var value any
		err := decoder.Decode(&value)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errors.New("structured evidence is incomplete or unreadable")
		}
		if err := s.value(value, depth+1); err != nil {
			return err
		}
	}
}

func (s *scanner) value(value any, depth int) error {
	s.nodes++
	if s.ctx.Err() != nil || depth > maxScanDepth || s.nodes > maxScanNodes {
		return errors.New("scan cancelled or structure exceeds work limit")
	}
	switch v := value.(type) {
	case string:
		return s.text(v, depth)
	case []any:
		for _, item := range v {
			if err := s.value(item, depth+1); err != nil {
				return err
			}
		}
	case map[string]any:
		for key, item := range v {
			if err := s.check([]byte(key), depth); err != nil {
				return err
			}
			handled, err := s.payload(key, item, v, depth)
			if err != nil {
				return err
			}
			if !handled {
				if err := s.value(item, depth+1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func jsonStart(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	switch data[0] {
	case '{', '[', '"':
		return true
	default:
		return false
	}
}

func consoleJSON(line []byte) ([]byte, bool) {
	start := bytes.IndexByte(line, '{')
	if start < 0 {
		return nil, false
	}
	suffix := bytes.TrimSpace(line[start+1:])
	if len(suffix) == 0 || suffix[0] == '"' || suffix[0] == '}' || bytes.Contains(line, []byte("payload_json")) {
		return line[start:], true
	}
	return nil, false
}

func (s *scanner) text(value string, depth int) error {
	if err := s.check([]byte(value), depth); err != nil {
		return err
	}
	trimmed := bytes.TrimSpace([]byte(value))
	if jsonStart(trimmed) {
		// Wildcard collector listeners are logged as [::]:port. A complete
		// numeric IP endpoint cannot contain a canary and is not a JSON array.
		if _, err := netip.ParseAddrPort(string(trimmed)); err == nil {
			return nil
		}
		return s.documents(trimmed, depth+1)
	}
	return nil
}

func payloadKey(key string) bool {
	switch key {
	case "data", "bytesValue", "bytes_value":
		return true
	default:
		return false
	}
}

func (s *scanner) payload(key string, item any, object map[string]any, depth int) (bool, error) {
	if !payloadKey(key) {
		return false, nil
	}
	encoded, ok := item.(string)
	if !ok {
		return false, nil
	}
	if len(encoded) > MaxSurfaceBytes {
		return true, errors.New("encoded payload exceeds work limit")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return true, errors.New("unreadable encoded payload")
	}
	if kind, ok := object["kind"].(string); key == "data" && ok {
		return true, s.sketch(decoded, kind, depth+1)
	}
	return true, s.scan(decoded, depth+1)
}

func (s *scanner) sketch(data []byte, kind string, depth int) error {
	if err := s.check(data, depth); err != nil {
		return err
	}
	var err error
	switch kind {
	case "hllpp":
		_, err = hllpp.Parse(data)
	case "frequent_items":
		_, err = frequentitems.Parse(data)
	case "bloom":
		_, err = bloom.Parse(data)
	case "minhash":
		_, err = minhash.Parse(data)
	default:
		return errors.New("unknown sketch payload kind")
	}
	if err != nil {
		return errors.New("sketch payload cannot be decoded")
	}
	return nil
}
