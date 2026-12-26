package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

type pluginConfig struct {
	assumeIdleOnStart bool
	trackProviders    []string
	rules             []overflowRule
	redirectFraction  float64
}

type overflowRule struct {
	name               string
	sourceProvider     string
	targetProvider     string
	idleThreshold      time.Duration
	mode               string
	sourceModels       []string
	modelMap           map[string]string
	defaultTargetModel string
}

type rawPluginConfig struct {
	AssumeIdleOnStart bool      `json:"assume_idle_on_start"`
	TrackProviders    []string  `json:"track_providers"`
	Rules             []rawRule `json:"rules"`
	RedirectFraction  *float64  `json:"redirect_fraction"`
}

type rawRule struct {
	Name               string            `json:"name"`
	SourceProvider     string            `json:"source_provider"`
	TargetProvider     string            `json:"target_provider"`
	IdleThreshold      json.RawMessage   `json:"idle_threshold"`
	Mode               string            `json:"mode"`
	SourceModels       []string          `json:"source_models"`
	ModelMap           map[string]string `json:"model_map"`
	DefaultTargetModel string            `json:"default_target_model"`
}

func parseConfig(input any) (*pluginConfig, error) {
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("marshal plugin config: %w", err)
	}
	var raw rawPluginConfig
	if err := json.Unmarshal(encoded, &raw); err != nil {
		return nil, fmt.Errorf("decode plugin config: %w", err)
	}
	redirectFraction := 1.0
	if raw.RedirectFraction != nil {
		redirectFraction = *raw.RedirectFraction
	}
	if math.IsNaN(redirectFraction) || math.IsInf(redirectFraction, 0) || redirectFraction < 0 || redirectFraction > 1 {
		return nil, fmt.Errorf("redirect_fraction must be between 0 and 1")
	}
	if len(raw.Rules) == 0 {
		return nil, fmt.Errorf("at least one rule is required")
	}
	config := &pluginConfig{
		assumeIdleOnStart: raw.AssumeIdleOnStart,
		trackProviders:    raw.TrackProviders,
		rules:             make([]overflowRule, 0, len(raw.Rules)),
		redirectFraction:  redirectFraction,
	}
	for index, rawRule := range raw.Rules {
		sourceProvider := strings.TrimSpace(rawRule.SourceProvider)
		targetProvider := strings.TrimSpace(rawRule.TargetProvider)
		if sourceProvider == "" || targetProvider == "" {
			return nil, fmt.Errorf("rule %d source_provider and target_provider are required", index)
		}
		if sourceProvider == targetProvider {
			return nil, fmt.Errorf("rule %d source_provider and target_provider must differ", index)
		}
		threshold, err := parseDuration(rawRule.IdleThreshold)
		if err != nil {
			return nil, fmt.Errorf("rule %d idle_threshold: %w", index, err)
		}
		mode := rawRule.Mode
		if mode == "" {
			mode = "primary"
		}
		if mode != "primary" && mode != "fallback" {
			return nil, fmt.Errorf("rule %d mode must be %q or %q", index, "primary", "fallback")
		}
		if len(rawRule.ModelMap) == 0 && rawRule.DefaultTargetModel == "" {
			return nil, fmt.Errorf("rule %d requires model_map or default_target_model", index)
		}
		config.rules = append(config.rules, overflowRule{
			name:               rawRule.Name,
			sourceProvider:     sourceProvider,
			targetProvider:     targetProvider,
			idleThreshold:      threshold,
			mode:               mode,
			sourceModels:       rawRule.SourceModels,
			modelMap:           rawRule.ModelMap,
			defaultTargetModel: rawRule.DefaultTargetModel,
		})
	}
	return config, nil
}

func parseDuration(raw json.RawMessage) (time.Duration, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, fmt.Errorf("value is required")
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		parsed, err := time.ParseDuration(text)
		if err != nil {
			return 0, err
		}
		if parsed < 0 {
			return 0, fmt.Errorf("duration must not be negative")
		}
		return parsed, nil
	}
	var seconds float64
	if err := json.Unmarshal(raw, &seconds); err != nil {
		return 0, fmt.Errorf("use a duration string such as \"10m\" or a number of seconds")
	}
	if seconds < 0 {
		return 0, fmt.Errorf("duration must not be negative")
	}
	return time.Duration(seconds * float64(time.Second)), nil
}
