// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex
package privacyproof

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

const maxPipelines = 64
const maxComponents = 64
const maxLogWriters = 16

type SurfaceKind string

const (
	KindMetrics   SurfaceKind = "metrics"
	KindLogs      SurfaceKind = "logs"
	KindSummaries SurfaceKind = "summaries"
	KindTraces    SurfaceKind = "traces"
)

type Target struct {
	URL         string `json:"url,omitempty"`
	File        string `json:"file,omitempty"`
	Directory   string `json:"directory,omitempty"`
	HeadersFile string `json:"headers_file,omitempty"`
}

type Plan struct {
	Config      string            `json:"config"`
	OTLPHTTP    Target            `json:"otlp_http"`
	OTLPGRPC    GRPCTarget        `json:"otlp_grpc"`
	Surfaces    map[string]Target `json:"surfaces"`
	QuietWindow bool              `json:"quiet_window"`
}

type Surface struct {
	ID   string
	Kind SurfaceKind
}
type Inventory struct{ Required, Disabled []Surface }

type connectorOutputs struct {
	TopK    *int `yaml:"topk"`
	Summary struct {
		Directory string `yaml:"directory"`
	} `yaml:"summary_export"`
}
type pipeline struct {
	Receivers []string `yaml:"receivers"`
	Exporters []string `yaml:"exporters"`
}
type collectorConfig struct {
	Connectors map[string]connectorOutputs `yaml:"connectors"`
	Exporters  map[string]yaml.Node        `yaml:"exporters"`
	Service    struct {
		Pipelines map[string]pipeline `yaml:"pipelines"`
		Telemetry struct {
			Logs struct {
				OutputPaths []string `yaml:"output_paths"`
			} `yaml:"logs"`
		} `yaml:"telemetry"`
	} `yaml:"service"`
}

// InventoryConfig fails closed on branches the probe does not know how to
// exercise. It never silently drops an exporter from the checklist.
func InventoryConfig(data []byte) (Inventory, error) {
	var config collectorConfig
	if yaml.Unmarshal(data, &config) != nil {
		return Inventory{}, errors.New("cannot parse collector config")
	}
	if len(config.Service.Pipelines) == 0 || len(config.Service.Pipelines) > maxPipelines {
		return Inventory{}, errors.New("expected 1 to 64 pipelines")
	}
	if len(config.Exporters) > maxComponents || len(config.Connectors) > maxComponents {
		return Inventory{}, errors.New("component count exceeds inventory limit")
	}
	required := map[string]SurfaceKind{}
	active := map[string]bool{}
	for name, path := range config.Service.Pipelines {
		if err := collectPipeline(config, name, path, required, active); err != nil {
			return Inventory{}, err
		}
	}
	if len(active) != 1 {
		return Inventory{}, errors.New("proof requires exactly one active genaisketch connector")
	}
	var disabled []Surface
	for id := range active {
		var err error
		disabled, err = connectorSurfaces(id, config.Connectors[id], config.Service.Telemetry.Logs.OutputPaths, required)
		if err != nil {
			return Inventory{}, err
		}
	}
	if len(required) == 0 {
		return Inventory{}, errors.New("config has no readable exports")
	}
	return finishInventory(required, disabled), nil
}

func collectPipeline(config collectorConfig, name string, path pipeline, required map[string]SurfaceKind, active map[string]bool) error {
	signal := strings.SplitN(name, "/", 2)[0]
	if signal != "traces" && signal != "metrics" {
		return fmt.Errorf("unsupported pipeline signal %q; no proof issued", signal)
	}
	if len(path.Exporters) > maxComponents || len(path.Receivers) > maxComponents {
		return errors.New("pipeline component count exceeds inventory limit")
	}
	for _, exporter := range path.Exporters {
		kind := strings.SplitN(exporter, "/", 2)[0]
		if kind == "genaisketch" {
			if signal != "traces" {
				return errors.New("unsupported connector direction")
			}
			if _, ok := config.Connectors[exporter]; !ok {
				return errors.New("connector definition missing")
			}
			active[exporter] = true
			continue
		}
		if _, ok := config.Exporters[exporter]; !ok {
			return errors.New("exporter definition missing")
		}
		if signal == "traces" {
			required["traces/"+exporter] = KindTraces
			continue
		}
		if kind != "prometheus" {
			return fmt.Errorf("unsupported metrics exporter %q; no proof issued", exporter)
		}
		required["metrics/"+exporter] = KindMetrics
	}
	return nil
}

func connectorSurfaces(id string, connector connectorOutputs, paths []string, required map[string]SurfaceKind) ([]Surface, error) {
	var disabled []Surface
	if len(paths) > maxLogWriters {
		return nil, errors.New("too many collector-log destinations")
	}
	if connector.TopK == nil || *connector.TopK > 0 {
		if len(paths) <= 1 {
			required["logs/"+id] = KindLogs
		} else {
			for i := range paths {
				required[fmt.Sprintf("logs/%s/%d", id, i)] = KindLogs
			}
		}
	} else {
		disabled = append(disabled, Surface{"logs/" + id, KindLogs})
	}
	if connector.Summary.Directory != "" {
		required["summaries/"+id] = KindSummaries
	} else {
		disabled = append(disabled, Surface{"summaries/" + id, KindSummaries})
	}
	return disabled, nil
}

func finishInventory(required map[string]SurfaceKind, disabled []Surface) Inventory {
	result := Inventory{Disabled: disabled}
	seen := map[SurfaceKind]bool{}
	for id, kind := range required {
		result.Required = append(result.Required, Surface{id, kind})
		seen[kind] = true
	}
	for _, kind := range []SurfaceKind{KindMetrics, KindTraces} {
		if !seen[kind] {
			result.Disabled = append(result.Disabled, Surface{ID: string(kind), Kind: kind})
		}
	}
	sort.Slice(result.Required, func(i, j int) bool { return result.Required[i].ID < result.Required[j].ID })
	sort.Slice(result.Disabled, func(i, j int) bool { return result.Disabled[i].ID < result.Disabled[j].ID })
	return result
}

func (p Plan) Validate(inventory Inventory) error {
	if !p.QuietWindow {
		return errors.New("quiet_window must affirm no unrelated traffic during the probe")
	}
	if err := p.validateIngress(); err != nil {
		return err
	}
	if len(p.Surfaces) != len(inventory.Required) {
		return errors.New("surface bindings do not cover exactly the active exports")
	}
	for _, surface := range inventory.Required {
		target, ok := p.Surfaces[surface.ID]
		if !ok {
			return fmt.Errorf("missing surface binding %q", surface.ID)
		}
		if err := target.validate(surface.Kind); err != nil {
			return fmt.Errorf("surface %q: %w", surface.ID, err)
		}
	}
	return nil
}

func (p Plan) validateIngress() error {
	if p.Config == "" {
		return errors.New("collector config is required")
	}
	if (p.OTLPHTTP.URL == "") == (p.OTLPGRPC.Endpoint == "") {
		return errors.New("exactly one OTLP/HTTP or OTLP/gRPC ingress is required")
	}
	if p.OTLPHTTP.File != "" || p.OTLPHTTP.Directory != "" {
		return errors.New("OTLP/HTTP ingress needs a URL, not an evidence file")
	}
	return nil
}

func (target Target) validate(kind SurfaceKind) error {
	count := 0
	for _, value := range []string{target.URL, target.File, target.Directory} {
		if value != "" {
			count++
		}
	}
	if count != 1 {
		return errors.New("expected exactly one URL, file or directory")
	}
	if kind == KindSummaries {
		if target.Directory == "" {
			return errors.New("summary evidence requires a directory")
		}
	} else if target.Directory != "" {
		return errors.New("this surface requires a file or URL")
	}
	if target.HeadersFile != "" && target.URL == "" {
		return errors.New("headers_file needs a URL")
	}
	return nil
}
