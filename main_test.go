package main

import (
	"testing"

	"github.com/maximhq/bifrost/core/schemas"
)

func exportedTestConfig() map[string]any {
	return map[string]any{
		"assume_idle_on_start": true,
		"rules": []any{
			map[string]any{
				"name":            "max-to-ultra",
				"source_provider": "oMLX",
				"target_provider": "oMLX-Ultra",
				"idle_threshold":  "10m",
				"mode":            "primary",
				"model_map":       map[string]any{"swift_q4": "swift_q4"},
			},
		},
	}
}

func TestExportedPluginLifecycleAndHooks(t *testing.T) {
	if err := Cleanup(); err != nil {
		t.Fatalf("initial Cleanup returned an error: %v", err)
	}
	if err := Init(exportedTestConfig()); err != nil {
		t.Fatalf("Init returned an error: %v", err)
	}
	if name := GetName(); name != "idle-overflow" {
		t.Fatalf("GetName = %q, want idle-overflow", name)
	}

	ctx := newHookContext()
	ctx.SetValue(schemas.BifrostContextKeyFallbackIndex, 0)
	req := newChatRequest("oMLX", "swift_q4")
	if err := PreRequestHook(ctx, req); err != nil {
		t.Fatalf("PreRequestHook returned an error: %v", err)
	}
	provider, _, _ := req.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX-Ultra") {
		t.Fatalf("exported hook route = %s, want oMLX-Ultra", provider)
	}
	if _, _, err := PreLLMHook(ctx, req); err != nil {
		t.Fatalf("PreLLMHook returned an error: %v", err)
	}
	if _, _, err := PostLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("PostLLMHook returned an error: %v", err)
	}
	if err := HTTPTransportPostHook(ctx, nil, nil); err != nil {
		t.Fatalf("HTTPTransportPostHook returned an error: %v", err)
	}
	if err := Cleanup(); err != nil {
		t.Fatalf("Cleanup returned an error: %v", err)
	}
	if err := Cleanup(); err != nil {
		t.Fatalf("second Cleanup returned an error: %v", err)
	}

	afterCleanupReq := newChatRequest("oMLX", "swift_q4")
	if err := PreRequestHook(newHookContext(), afterCleanupReq); err != nil {
		t.Fatalf("post-cleanup PreRequestHook returned an error: %v", err)
	}
	provider, _, _ = afterCleanupReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") {
		t.Fatal("hook still routed requests after Cleanup")
	}
}
