// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package otlphttpkeepaliveconverter

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/collector/confmap"
)

type converter struct{}

func NewFactory() confmap.ConverterFactory {
	return confmap.NewConverterFactory(func(confmap.ConverterSettings) confmap.Converter {
		return converter{}
	})
}

func (converter) Convert(_ context.Context, conf *confmap.Conf) error {
	receivers, ok := conf.Get("receivers").(map[string]any)
	if !ok {
		return nil
	}
	for id := range receivers {
		if id != "otlp" && !strings.HasPrefix(id, "otlp/") {
			continue
		}
		base := "receivers::" + id + "::protocols::http"
		legacyEnabled := base + "::keep_alives_enabled"
		legacyIdle := base + "::idle_timeout"
		idleSet := conf.IsSet(legacyIdle)
		if !conf.IsSet(legacyEnabled) && !idleSet {
			continue
		}
		enabled := true
		if conf.IsSet(legacyEnabled) {
			var err error
			enabled, err = parseBool(conf.Get(legacyEnabled))
			if err != nil {
				return fmt.Errorf("%s: %w", legacyEnabled, err)
			}
		}
		idle := conf.Get(legacyIdle)
		zeroIdle := true
		if idleSet {
			var err error
			zeroIdle, err = isZeroDuration(idle)
			if err != nil {
				return fmt.Errorf("%s: %w", legacyIdle, err)
			}
		}
		modernSet := conf.IsSet(base+"::keepalive") && conf.Get(base+"::keepalive") != nil
		if (!enabled || !zeroIdle) && modernSet {
			return fmt.Errorf("%s: cannot combine deprecated keepalive fields with keepalive", base)
		}
		conf.Delete(legacyEnabled)
		conf.Delete(legacyIdle)
		modern := map[string]any{}
		if !enabled {
			modern["enabled"] = false
		}
		if idleSet && !modernSet {
			modern["idle_timeout"] = idle
		}
		if len(modern) > 0 {
			if err := conf.Merge(confmap.NewFromStringMap(map[string]any{
				"receivers": map[string]any{id: map[string]any{
					"protocols": map[string]any{"http": map[string]any{
						"keepalive": modern,
					}},
				}},
			})); err != nil {
				return fmt.Errorf("%s: %w", base, err)
			}
		}
	}
	return nil
}

func isZeroDuration(value any) (bool, error) {
	switch value := value.(type) {
	case nil:
		return true, nil
	case int:
		return value == 0, nil
	case int64:
		return value == 0, nil
	case time.Duration:
		return value == 0, nil
	case string:
		duration, err := time.ParseDuration(value)
		return duration == 0, err
	default:
		return false, fmt.Errorf("expected duration, got %T", value)
	}
}

func parseBool(value any) (bool, error) {
	switch value := value.(type) {
	case bool:
		return value, nil
	case string:
		return strconv.ParseBool(value)
	default:
		return false, fmt.Errorf("expected boolean, got %T", value)
	}
}
