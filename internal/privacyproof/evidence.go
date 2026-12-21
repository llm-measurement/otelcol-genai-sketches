// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/llm-measurement/llm-sketchkit/go/sketchkit/summary"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

const maxSummaryEntries = 1024
const maxSummaryFiles = 512
const maxSummaryBytes = 64 << 20

type summaryIdentity struct {
	producer, epoch string
	window          int64
}

type evidence struct {
	bodies [][]byte
	bytes  int
	digest string
	counts map[summaryIdentity]uint64
}

func readEvidence(ctx context.Context, client *http.Client, target Target) (evidence, error) {
	current := evidence{counts: map[summaryIdentity]uint64{}}
	if target.Directory != "" {
		if err := current.readSummaries(target.Directory); err != nil {
			return current, err
		}
	} else {
		var body []byte
		var err error
		if target.URL != "" {
			body, err = request(ctx, client, http.MethodGet, target, nil)
		} else {
			body, err = ReadFile(target.File, MaxSurfaceBytes)
		}
		if err != nil {
			return current, err
		}
		current.bodies = [][]byte{body}
		current.bytes = len(body)
	}
	digest := sha256.New()
	for _, body := range current.bodies {
		// hash.Hash.Write cannot fail.
		_, _ = digest.Write([]byte(strconv.Itoa(len(body)) + ":"))
		_, _ = digest.Write(body)
	}
	current.digest = hex.EncodeToString(digest.Sum(nil))
	return current, nil
}

func (current *evidence) readSummaries(directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return errors.New("summary directory cannot be read")
	}
	if len(entries) > maxSummaryEntries {
		return errors.New("summary directory exceeds entry limit")
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("invalid summary entry")
		}
		data, err := ReadFile(filepath.Join(directory, entry.Name()), MaxSurfaceBytes)
		if err != nil {
			return err
		}
		doc, err := summary.Parse(data)
		if err != nil {
			return errors.New("summary document cannot be decoded")
		}
		current.counts[summaryKey(doc)] = doc.Counters["requests"]
		current.bodies = append(current.bodies, data)
		current.bytes += len(data)
		if current.bytes > maxSummaryBytes {
			return errors.New("total evidence exceeds scan limit")
		}
		if len(current.bodies) > maxSummaryFiles {
			return errors.New("summary count exceeds scan limit")
		}
	}
	return nil
}

func summaryKey(doc summary.Envelope) summaryIdentity {
	return summaryIdentity{producer: doc.ProducerID, epoch: doc.Epoch, window: doc.WindowStart}
}

func witness(kind SurfaceKind, current, before evidence, probe Probe, sentAt int64) (bool, error) {
	switch kind {
	case "metrics":
		return metricWitness(current.bodies[0], probe.Model)
	case "logs":
		return logWitness(current.bodies[0], before.bytes, probe.Model)
	case "summaries":
		return summaryWitness(current, before, sentAt)
	case "traces":
		return traceWitness(current.bodies[0], probe.TraceID)
	default:
		return false, errors.New("unsupported evidence format")
	}
}

func metricWitness(data []byte, probeModel string) (bool, error) {
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(data))
	if err != nil {
		return false, errors.New("Prometheus evidence cannot be parsed")
	}
	for _, metric := range families["gen_ai_sketch_requests_total"].GetMetric() {
		value := metric.GetCounter().GetValue()
		if value < 1 || math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		for _, label := range metric.Label {
			if strings.Contains(label.GetValue(), probeModel) {
				return true, nil
			}
		}
	}
	return false, nil
}

func logWitness(data []byte, previousSize int, probeModel string) (bool, error) {
	if len(data) < previousSize {
		return false, errors.New("log rotated or shrank during probe")
	}
	for _, line := range bytes.Split(data[previousSize:], []byte("\n")) {
		if !bytes.Contains(line, []byte("genaisketch topk snapshot")) {
			continue
		}
		slices, err := decodeLogSnapshot(line)
		if err != nil {
			return false, err
		}
		for _, slice := range slices {
			if strings.Contains(slice.Value, probeModel) {
				return true, nil
			}
		}
	}
	return false, nil
}

type logSlice struct {
	Value string `json:"slice_value"`
}

func decodeLogSnapshot(line []byte) ([]logSlice, error) {
	start := bytes.IndexByte(line, '{')
	if start < 0 {
		return nil, errors.New("top-k snapshot cannot be decoded")
	}
	var entry struct {
		Payload json.RawMessage `json:"payload_json"`
	}
	if json.Unmarshal(line[start:], &entry) != nil {
		return nil, errors.New("top-k log cannot be decoded")
	}
	payload := []byte(entry.Payload)
	if len(payload) > 0 && payload[0] == '"' {
		var text string
		if json.Unmarshal(payload, &text) != nil {
			return nil, errors.New("top-k payload cannot be decoded")
		}
		payload = []byte(text)
	}
	var snapshot struct {
		Slices []logSlice `json:"slices"`
	}
	if json.Unmarshal(payload, &snapshot) != nil {
		return nil, errors.New("top-k payload cannot be decoded")
	}
	return snapshot.Slices, nil
}

func summaryWitness(current, before evidence, sentAt int64) (bool, error) {
	for _, data := range current.bodies {
		doc, err := summary.Parse(data)
		if err != nil {
			return false, errors.New("summary document cannot be decoded")
		}
		if doc.ObservedEnd >= sentAt && doc.Counters["requests"] > before.counts[summaryKey(doc)] {
			return true, nil
		}
	}
	return false, nil
}

func traceWitness(data, traceID []byte) (bool, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	found := false
	for {
		var raw json.RawMessage
		err := decoder.Decode(&raw)
		if errors.Is(err, io.EOF) {
			return found, nil
		}
		if err != nil {
			return false, errors.New("forwarded copy must be complete OTLP JSON or JSONL")
		}
		request, err := parseTraceJSON(raw)
		if err != nil {
			return false, errors.New("forwarded copy is not an OTLP trace export")
		}
		for _, resource := range request.ResourceSpans {
			for _, scope := range resource.ScopeSpans {
				for _, span := range scope.Spans {
					if bytes.Equal(span.TraceId, traceID) {
						found = true
					}
				}
			}
		}
	}
}
