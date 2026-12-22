//go:build integration

// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package integration

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Collector logs are written by exec's copy goroutine while tests poll them.
type collectorOutput struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *collectorOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *collectorOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

func TestCollectorOutputConcurrentSnapshots(t *testing.T) {
	var output collectorOutput
	var workers sync.WaitGroup
	const count = 1000
	for range 4 {
		workers.Go(func() {
			for range count {
				if _, err := output.Write([]byte("entry\n")); err != nil {
					t.Error(err)
				}
			}
		})
		workers.Go(func() {
			for range count {
				if snapshot := output.String(); strings.Count(snapshot, "entry\n")*6 != len(snapshot) {
					t.Error("snapshot contains an incomplete write")
				}
			}
		})
	}
	workers.Wait()
	if got := strings.Count(output.String(), "entry\n"); got != 4*count {
		t.Fatalf("entries=%d want %d", got, 4*count)
	}
}

func TestCollectorOutputWaitsForCompleteRecord(t *testing.T) {
	var output collectorOutput
	_, _ = output.Write([]byte("topk snapshot {\"payload\":\""))
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(100 * time.Millisecond)
		_, _ = output.Write([]byte("safe\"}\n"))
	}()
	defer func() { <-done }()
	got := waitForOutputEventually(t, &output, regexp.MustCompile("topk snapshot"))
	if want := "topk snapshot {\"payload\":\"safe\"}\n"; got != want {
		t.Fatalf("read before the complete log record arrived: %q", got)
	}
}
