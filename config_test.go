package main

import (
	"testing"
	"time"
)

func TestParseConfigReadsThresholdAndModelMap(t *testing.T) {
	config, err := parseConfig(map[string]any{
		"assume_idle_on_start": true,
		"rules": []any{
			map[string]any{
				"name":            "max-to-ultra",
				"source_provider": "oMLX",
				"target_provider": "oMLX-Ultra",
				"idle_threshold":  "10m",
				"mode":            "primary",
				"model_map": map[string]any{
					"swift_q4": "swift_q4",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("parseConfig returned an error: %v", err)
	}
	if !config.assumeIdleOnStart {
		t.Fatal("assume_idle_on_start was not preserved")
	}
	if len(config.rules) != 1 {
		t.Fatalf("got %d rules, want 1", len(config.rules))
	}
	rule := config.rules[0]
	if rule.name != "max-to-ultra" || rule.sourceProvider != "oMLX" || rule.targetProvider != "oMLX-Ultra" {
		t.Fatalf("rule identity was not parsed correctly: %+v", rule)
	}
	if rule.idleThreshold != 10*time.Minute {
		t.Fatalf("idle threshold = %s, want 10m", rule.idleThreshold)
	}
	if rule.mode != "primary" {
		t.Fatalf("mode = %q, want primary", rule.mode)
	}
	if rule.modelMap["swift_q4"] != "swift_q4" {
		t.Fatalf("model map was not parsed: %+v", rule.modelMap)
	}
}

func TestParseConfigRedirectFraction(t *testing.T) {
	tests := []struct {
		name    string
		value   any
		want    float64
		wantErr bool
	}{
		{name: "default", want: 1},
		{name: "zero", value: 0, want: 0},
		{name: "half", value: 0.5, want: 0.5},
		{name: "one", value: 1, want: 1},
		{name: "negative", value: -0.01, wantErr: true},
		{name: "above one", value: 1.01, wantErr: true},
		{name: "string", value: "0.5", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := map[string]any{
				"rules": []any{
					map[string]any{
						"source_provider": "oMLX",
						"target_provider": "oMLX-Ultra",
						"idle_threshold":  "10m",
						"model_map":       map[string]any{"swift_q4": "swift_q4"},
					},
				},
			}
			if test.value != nil {
				input["redirect_fraction"] = test.value
			}

			config, err := parseConfig(input)
			if test.wantErr {
				if err == nil {
					t.Fatal("invalid redirect_fraction should be rejected")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseConfig returned an error: %v", err)
			}
			if config.redirectFraction != test.want {
				t.Fatalf("redirect fraction = %v, want %v", config.redirectFraction, test.want)
			}
		})
	}
}

func TestParseConfigRejectsUnknownMode(t *testing.T) {
	_, err := parseConfig(map[string]any{
		"rules": []any{
			map[string]any{
				"source_provider": "oMLX",
				"target_provider": "oMLX-Ultra",
				"idle_threshold":  "10m",
				"mode":            "sometimes",
				"model_map":       map[string]any{"swift_q4": "swift_q4"},
			},
		},
	})
	if err == nil {
		t.Fatal("unknown mode should be rejected")
	}
}

func TestParseConfigRequiresModelMapping(t *testing.T) {
	_, err := parseConfig(map[string]any{
		"rules": []any{
			map[string]any{
				"source_provider": "oMLX",
				"target_provider": "oMLX-Ultra",
				"idle_threshold":  "10m",
			},
		},
	})
	if err == nil {
		t.Fatal("a rule without model_map or default_target_model should be rejected")
	}
}

func TestParseConfigRequiresAtLeastOneRule(t *testing.T) {
	if _, err := parseConfig(map[string]any{"rules": []any{}}); err == nil {
		t.Fatal("an empty rules list should be rejected")
	}
}

func TestParseConfigValidatesProviderPair(t *testing.T) {
	tests := []struct {
		name   string
		source string
		target string
	}{
		{name: "empty source", source: "", target: "oMLX-Ultra"},
		{name: "empty target", source: "oMLX", target: ""},
		{name: "same provider", source: "oMLX", target: "oMLX"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseConfig(map[string]any{
				"rules": []any{
					map[string]any{
						"source_provider": test.source,
						"target_provider": test.target,
						"idle_threshold":  "10m",
						"model_map":       map[string]any{"swift_q4": "swift_q4"},
					},
				},
			})
			if err == nil {
				t.Fatal("invalid provider pair should be rejected")
			}
		})
	}
}
