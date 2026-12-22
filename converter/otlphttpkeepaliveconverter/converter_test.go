// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package otlphttpkeepaliveconverter

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"go.opentelemetry.io/collector/confmap"
)

func TestConvertLegacyOTLPHTTPKeepalive(t *testing.T) {
	tests := []struct {
		name          string
		legacyEnabled any
		legacyIdle    any
		modern        any
		want          any
		wantErr       bool
	}{
		{name: "ordinary config"},
		{name: "modern config", modern: map[string]any{"enabled": false}, want: map[string]any{"enabled": false}},
		{name: "disabled", legacyEnabled: false, want: map[string]any{"enabled": false}},
		{name: "disabled string", legacyEnabled: "false", want: map[string]any{"enabled": false}},
		{name: "enabled no-op", legacyEnabled: true},
		{name: "enabled with modern", legacyEnabled: true, modern: map[string]any{"enabled": false}, want: map[string]any{"enabled": false}},
		{name: "idle timeout", legacyIdle: "15s", want: map[string]any{"idle_timeout": "15s"}},
		{name: "explicit zero idle", legacyIdle: "0s", want: map[string]any{"idle_timeout": "0s"}},
		{name: "zero idle with modern", legacyIdle: "0s", modern: map[string]any{"idle_timeout": "30s"}, want: map[string]any{"idle_timeout": "30s"}},
		{name: "disabled with idle", legacyEnabled: false, legacyIdle: "15s", want: map[string]any{"enabled": false, "idle_timeout": "15s"}},
		{name: "conflicting disabled", legacyEnabled: false, modern: map[string]any{"enabled": true}, wantErr: true},
		{name: "conflicting idle", legacyIdle: "15s", modern: map[string]any{"enabled": true}, wantErr: true},
		{name: "invalid legacy", legacyEnabled: "not-a-bool", wantErr: true},
		{name: "invalid duration", legacyIdle: "not-a-duration", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			http := map[string]any{"endpoint": "127.0.0.1:4318"}
			if tt.legacyEnabled != nil {
				http["keep_alives_enabled"] = tt.legacyEnabled
			}
			if tt.legacyIdle != nil {
				http["idle_timeout"] = tt.legacyIdle
			}
			if tt.modern != nil {
				http["keepalive"] = tt.modern
			}
			conf := confmap.NewFromStringMap(map[string]any{
				"receivers": map[string]any{
					"otlp/custom": map[string]any{"protocols": map[string]any{"http": http}},
					"other":       map[string]any{"keep_alives_enabled": false},
				},
			})
			before := conf.ToStringMap()
			err := (converter{}).Convert(context.Background(), conf)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected conversion error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.legacyEnabled == nil && tt.legacyIdle == nil && !reflect.DeepEqual(conf.ToStringMap(), before) {
				t.Fatal("config without legacy fields changed")
			}
			base := "receivers::otlp/custom::protocols::http"
			if conf.IsSet(base + "::keep_alives_enabled") {
				t.Fatal("legacy field remains")
			}
			if conf.IsSet(base + "::idle_timeout") {
				t.Fatal("legacy idle timeout remains")
			}
			if got := conf.Get(base + "::keepalive"); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("keepalive = %#v, want %#v", got, tt.want)
			}
			if got := conf.Get(base + "::endpoint"); got != "127.0.0.1:4318" {
				t.Fatalf("endpoint changed: %#v", got)
			}
			if !conf.IsSet("receivers::other::keep_alives_enabled") {
				t.Fatal("unrelated receiver changed")
			}
			if err := (converter{}).Convert(context.Background(), conf); err != nil {
				t.Fatalf("second conversion: %v", err)
			}
		})
	}
}

func TestConvertRejectsMalformedBoolean(t *testing.T) {
	conf := confmap.NewFromStringMap(map[string]any{"receivers": map[string]any{
		"otlp": map[string]any{"protocols": map[string]any{"http": map[string]any{"keep_alives_enabled": "invalid"}}},
	}})
	err := (converter{}).Convert(context.Background(), conf)
	if err == nil || !strings.Contains(err.Error(), "keep_alives_enabled") {
		t.Fatalf("error = %v, want legacy field path", err)
	}
}

func TestCollectorConverterFactoryCompatibility(t *testing.T) {
	convert := NewFactory().Create(confmap.ConverterSettings{})
	conf := confmap.NewFromStringMap(map[string]any{"receivers": map[string]any{
		"otlp": map[string]any{"protocols": map[string]any{"http": map[string]any{
			"keep_alives_enabled": false, "idle_timeout": "15s",
		}}},
	}})
	for range 2 {
		if err := convert.Convert(context.Background(), conf); err != nil {
			t.Fatal(err)
		}
	}
	base := "receivers::otlp::protocols::http"
	if conf.IsSet(base+"::keep_alives_enabled") || conf.IsSet(base+"::idle_timeout") {
		t.Fatal("factory-created converter retained legacy fields")
	}
	if got := conf.Get(base + "::keepalive"); !reflect.DeepEqual(got, map[string]any{"enabled": false, "idle_timeout": "15s"}) {
		t.Fatalf("converted keepalive = %#v", got)
	}
}
