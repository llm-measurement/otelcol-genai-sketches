// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"
	"unicode/utf8"
)

type SurfaceStatus string

const (
	StatusPending  SurfaceStatus = "WAIT"
	StatusPass     SurfaceStatus = "PASS"
	StatusFail     SurfaceStatus = "FAIL"
	StatusDisabled SurfaceStatus = "NOT_CONFIGURED"
	pollInterval                 = 200 * time.Millisecond
	maxWait                      = 5 * time.Minute
	maxConfigBytes               = 2 << 20
)

type SurfaceResult struct {
	Surface string        `json:"surface"`
	Status  SurfaceStatus `json:"status"`
	Reason  string        `json:"reason"`
	Bytes   int           `json:"bytes"`
	SHA256  string        `json:"sha256,omitempty"`
}

type Report struct {
	ConfigSHA256 string          `json:"config_sha256"`
	Model        string          `json:"probe_model"`
	TraceID      string          `json:"probe_trace_id"`
	StartedAt    time.Time       `json:"started_at"`
	FinishedAt   time.Time       `json:"finished_at"`
	Surfaces     []SurfaceResult `json:"surfaces"`
	Passed       bool            `json:"passed"`
}

// Run sends one canary only after every configured output is readable.
func Run(ctx context.Context, plan Plan, timeout time.Duration) (report Report, retErr error) {
	report.StartedAt = time.Now().UTC()
	defer report.finish()
	if timeout < time.Second || timeout > maxWait {
		return report, errors.New("wait must be between 1s and 5m")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	inventory, err := prepare(plan, &report)
	if err != nil {
		return report, err
	}
	probe, err := NewProbe()
	if err != nil {
		return report, errors.New("cannot create canary")
	}
	report.Model, report.TraceID = probe.Model, hex.EncodeToString(probe.TraceID)
	client := httpClient()
	defer client.CloseIdleConnections()
	check := probeCheck{plan: plan, inventory: inventory, probe: probe, client: client, report: &report, baseline: map[string]evidence{}}
	if err := check.captureBaseline(ctx); err != nil {
		return report, err
	}
	check.sentAt = time.Now().UnixNano()
	if err := sendProbe(ctx, client, plan, probe); err != nil {
		return report, err
	}
	retErr = check.poll(ctx)
	return report, retErr
}

func prepare(plan Plan, report *Report) (Inventory, error) {
	data, err := ReadFile(plan.Config, maxConfigBytes)
	if err != nil {
		return Inventory{}, err
	}
	digest := sha256.Sum256(data)
	report.ConfigSHA256 = hex.EncodeToString(digest[:])
	inventory, err := InventoryConfig(data)
	if err != nil {
		return Inventory{}, err
	}
	return inventory, plan.Validate(inventory)
}

func (report *Report) finish() {
	report.FinishedAt = time.Now().UTC()
	report.failPending("check stopped before fresh evidence was available")
}

func (report *Report) failPending(reason string) {
	for i := range report.Surfaces {
		if report.Surfaces[i].Status == StatusPending {
			report.Surfaces[i].Status = StatusFail
			report.Surfaces[i].Reason = reason
		}
	}
}

func (report *Report) state() (ready, failed bool) {
	ready = true
	for _, result := range report.Surfaces {
		switch result.Status {
		case StatusPass, StatusDisabled:
		case StatusFail:
			ready = false
			failed = true
		default:
			ready = false
		}
	}
	return ready, failed
}

type probeCheck struct {
	plan      Plan
	inventory Inventory
	probe     Probe
	client    *http.Client
	report    *Report
	baseline  map[string]evidence
	sentAt    int64
}

func (check *probeCheck) captureBaseline(ctx context.Context) error {
	for _, surface := range check.inventory.Required {
		before, err := readEvidence(ctx, check.client, check.plan.Surfaces[surface.ID])
		result := SurfaceResult{Surface: surface.ID, Status: StatusPending, Reason: "fresh canary evidence not yet observed"}
		if err != nil {
			result.Status = StatusFail
			result.Reason = err.Error()
		} else {
			// Retain only counts/size, not another copy of private telemetry.
			check.baseline[surface.ID] = evidence{bytes: before.bytes, counts: before.counts}
		}
		check.report.Surfaces = append(check.report.Surfaces, result)
	}
	for _, surface := range check.inventory.Disabled {
		check.report.Surfaces = append(check.report.Surfaces, SurfaceResult{Surface: surface.ID, Status: StatusDisabled, Reason: "disabled in supplied config; not tested"})
	}
	if _, failed := check.report.state(); failed {
		return errors.New("unreadable surface; canary not sent")
	}
	return nil
}

func (check *probeCheck) poll(ctx context.Context) error {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		for i, surface := range check.inventory.Required {
			check.report.Surfaces[i] = check.inspect(ctx, surface)
		}
		ready, failed := check.report.state()
		if ready {
			check.report.Passed = true
			return nil
		}
		if failed {
			return errors.New("privacy check failed")
		}
		select {
		case <-ctx.Done():
			check.report.failPending("no fresh evidence before deadline")
			return errors.New("privacy check incomplete")
		case <-ticker.C:
		}
	}
}

func (check *probeCheck) inspect(ctx context.Context, surface Surface) SurfaceResult {
	result := SurfaceResult{Surface: surface.ID, Status: StatusFail}
	current, err := readEvidence(ctx, check.client, check.plan.Surfaces[surface.ID])
	if err == nil {
		err = scanText(ctx, current, check.probe.Values())
	}
	if err != nil {
		result.Reason = err.Error()
		return result
	}
	result.Bytes, result.SHA256 = current.bytes, current.digest
	observed, err := witness(surface.Kind, current, check.baseline[surface.ID], check.probe, check.sentAt)
	if err != nil {
		result.Reason = err.Error()
		return result
	}
	if observed {
		result.Status = StatusPass
		result.Reason = "fresh evidence observed; canaries absent"
	} else {
		result.Status = StatusPending
		result.Reason = "fresh canary evidence not yet observed"
	}
	return result
}

func scanText(ctx context.Context, current evidence, canaries []string) error {
	for _, body := range current.bodies {
		if !utf8.Valid(body) {
			return errors.New("surface is not UTF-8 text")
		}
	}
	return ScanBodies(ctx, current.bodies, canaries)
}
