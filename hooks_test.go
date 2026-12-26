package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

func newChatRequest(provider, model string) *schemas.BifrostRequest {
	return &schemas.BifrostRequest{
		ChatRequest: &schemas.BifrostChatRequest{
			Provider: schemas.ModelProvider(provider),
			Model:    model,
		},
	}
}

func newHookContext() *schemas.BifrostContext {
	return schemas.NewBifrostContext(context.Background(), time.Time{})
}

func hookTestConfig(mode string) *pluginConfig {
	return &pluginConfig{
		assumeIdleOnStart: true,
		redirectFraction:  1,
		rules: []overflowRule{
			{
				name:           "max-to-ultra",
				sourceProvider: "oMLX",
				targetProvider: "oMLX-Ultra",
				idleThreshold:  10 * time.Minute,
				mode:           mode,
				modelMap:       map[string]string{"swift_q4": "swift_q4"},
			},
		},
	}
}

func TestPreRequestRedirectsEligibleSourceToMappedTarget(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	ctx := newHookContext()
	req := newChatRequest("oMLX", "swift_q4")

	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}
	provider, model, _ := req.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX-Ultra") || model != "swift_q4" {
		t.Fatalf("route = %s/%s, want oMLX-Ultra/swift_q4", provider, model)
	}
}

func TestRedirectFractionUsesDeterministicLoadRatio(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	config := hookTestConfig("primary")
	config.redirectFraction = 0.5
	runtime := newPluginRuntime(config, func() time.Time { return now })

	wantProviders := []string{
		"oMLX-Ultra", "oMLX", "oMLX-Ultra", "oMLX",
		"oMLX-Ultra", "oMLX", "oMLX-Ultra", "oMLX",
	}
	for index, wantProvider := range wantProviders {
		ctx := newHookContext()
		ctx.SetValue(schemas.BifrostContextKeyFallbackIndex, 0)
		req := newChatRequest("oMLX", "swift_q4")
		if err := runtime.preRequestHook(ctx, req); err != nil {
			t.Fatalf("request %d preRequestHook returned an error: %v", index+1, err)
		}
		provider, _, _ := req.GetRequestFields()
		if string(provider) != wantProvider {
			t.Fatalf("request %d provider = %s, want %s", index+1, provider, wantProvider)
		}
		// Keep each request active so the next decision sees its concurrent load.
		if _, _, err := runtime.preLLMHook(ctx, req); err != nil {
			t.Fatalf("request %d preLLMHook returned an error: %v", index+1, err)
		}
	}
}

func TestLoadRatioDecisionLogIncludesCounts(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	config := hookTestConfig("primary")
	config.redirectFraction = 0.5
	runtime := newPluginRuntime(config, func() time.Time { return now })
	root, ctx := newLoggingContext(t)
	req := newChatRequest("oMLX", "swift_q4")

	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}
	want := "idle-overflow decision=redirect reason=load_ratio from=oMLX/swift_q4 to=oMLX-Ultra/swift_q4 rule=max-to-ultra source_inflight=0 target_inflight=0 idle=0s"
	if got := requireSinglePluginLog(t, root); got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
}

func TestRedirectFractionBoundaries(t *testing.T) {
	tests := []struct {
		name         string
		fraction     float64
		wantProvider string
		wantReason   string
	}{
		{name: "zero", fraction: 0, wantProvider: "oMLX", wantReason: "load_ratio_met"},
		{name: "one", fraction: 1, wantProvider: "oMLX-Ultra", wantReason: "idle"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
			config := hookTestConfig("primary")
			config.redirectFraction = test.fraction
			runtime := newPluginRuntime(config, func() time.Time { return now })
			root, ctx := newLoggingContext(t)
			req := newChatRequest("oMLX", "swift_q4")

			if err := runtime.preRequestHook(ctx, req); err != nil {
				t.Fatalf("preRequestHook returned an error: %v", err)
			}
			provider, _, _ := req.GetRequestFields()
			if string(provider) != test.wantProvider {
				t.Fatalf("provider = %s, want %s", provider, test.wantProvider)
			}
			if log := requireSinglePluginLog(t, root); !strings.Contains(log, "reason="+test.wantReason) {
				t.Fatalf("log = %q, want reason %q", log, test.wantReason)
			}
		})
	}
}

func TestLoadRatioKeepsSourceWhenTargetRatioIsMet(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	config := hookTestConfig("primary")
	config.redirectFraction = 0.5
	runtime := newPluginRuntime(config, func() time.Time { return now })

	firstCtx := newHookContext()
	firstCtx.SetValue(schemas.BifrostContextKeyFallbackIndex, 0)
	firstReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(firstCtx, firstReq); err != nil {
		t.Fatalf("first preRequestHook returned an error: %v", err)
	}
	if _, _, err := runtime.preLLMHook(firstCtx, firstReq); err != nil {
		t.Fatalf("first preLLMHook returned an error: %v", err)
	}

	root, secondCtx := newLoggingContext(t)
	secondCtx.SetValue(schemas.BifrostContextKeyFallbackIndex, 0)
	secondReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(secondCtx, secondReq); err != nil {
		t.Fatalf("second preRequestHook returned an error: %v", err)
	}
	provider, _, _ := secondReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") {
		t.Fatalf("provider = %s, want oMLX", provider)
	}
	want := "idle-overflow decision=keep reason=load_ratio_met from=oMLX/swift_q4 target=oMLX-Ultra/swift_q4 rule=max-to-ultra source_inflight=0 target_inflight=1 idle=0s"
	if got := requireSinglePluginLog(t, root); got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
}

func TestDirectTargetArrivalImmediatelyBlocksOverflow(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })

	directCtx := newHookContext()
	directReq := newChatRequest("oMLX-Ultra", "swift_q4")
	if err := runtime.preRequestHook(directCtx, directReq); err != nil {
		t.Fatalf("direct preRequestHook returned an error: %v", err)
	}

	overflowCtx := newHookContext()
	overflowReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(overflowCtx, overflowReq); err != nil {
		t.Fatalf("overflow preRequestHook returned an error: %v", err)
	}
	provider, _, _ := overflowReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") {
		t.Fatalf("request was redirected to %s despite an active direct Ultra request", provider)
	}
}

func TestOverflowCompletionThroughHooksDoesNotStartCooldown(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	ctx := newHookContext()
	ctx.SetValue(schemas.BifrostContextKeyFallbackIndex, 0)
	req := newChatRequest("oMLX", "swift_q4")

	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}
	if _, _, err := runtime.preLLMHook(ctx, req); err != nil {
		t.Fatalf("preLLMHook returned an error: %v", err)
	}
	now = now.Add(time.Minute)
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("postLLMHook returned an error: %v", err)
	}

	nextCtx := newHookContext()
	nextReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(nextCtx, nextReq); err != nil {
		t.Fatalf("next preRequestHook returned an error: %v", err)
	}
	provider, _, _ := nextReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX-Ultra") {
		t.Fatalf("overflow completion started a cooldown; next route stayed on %s", provider)
	}
}

func TestDirectCompletionStartsCooldownAtFinish(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	directCtx := newHookContext()
	directReq := newChatRequest("oMLX-Ultra", "swift_q4")
	if err := runtime.preRequestHook(directCtx, directReq); err != nil {
		t.Fatalf("direct preRequestHook returned an error: %v", err)
	}
	if _, _, err := runtime.preLLMHook(directCtx, directReq); err != nil {
		t.Fatalf("direct preLLMHook returned an error: %v", err)
	}
	now = now.Add(time.Minute)
	if _, _, err := runtime.postLLMHook(directCtx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("direct postLLMHook returned an error: %v", err)
	}

	now = now.Add(9 * time.Minute)
	blockedReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), blockedReq); err != nil {
		t.Fatalf("blocked preRequestHook returned an error: %v", err)
	}
	provider, _, _ := blockedReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") {
		t.Fatal("overflow resumed before ten minutes had elapsed since direct completion")
	}

	now = now.Add(time.Minute)
	eligibleReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), eligibleReq); err != nil {
		t.Fatalf("eligible preRequestHook returned an error: %v", err)
	}
	provider, _, _ = eligibleReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX-Ultra") {
		t.Fatalf("overflow did not resume after the completion cooldown; route stayed on %s", provider)
	}
}

func TestStreamingDirectRequestFinishesOnlyOnFinalChunk(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	ctx := newHookContext()
	ctx.SetValue(schemas.BifrostContextKeyStreamStartTime, now)
	ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, false)
	req := newChatRequest("oMLX-Ultra", "swift_q4")
	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}
	if _, _, err := runtime.preLLMHook(ctx, req); err != nil {
		t.Fatalf("preLLMHook returned an error: %v", err)
	}

	now = now.Add(time.Minute)
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("intermediate postLLMHook returned an error: %v", err)
	}
	now = now.Add(10 * time.Minute)
	blockedReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), blockedReq); err != nil {
		t.Fatalf("blocked preRequestHook returned an error: %v", err)
	}
	provider, _, _ := blockedReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") {
		t.Fatal("an intermediate stream chunk was treated as request completion")
	}

	ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("final postLLMHook returned an error: %v", err)
	}
	now = now.Add(10 * time.Minute)
	eligibleReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), eligibleReq); err != nil {
		t.Fatalf("eligible preRequestHook returned an error: %v", err)
	}
	provider, _, _ = eligibleReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX-Ultra") {
		t.Fatalf("cooldown did not start at the final chunk; route stayed on %s", provider)
	}
}

func TestFallbackOverflowCompletionDoesNotResetIdle(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("fallback"), func() time.Time { return now })
	ctx := newHookContext()
	req := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}
	provider, _, fallbacks := req.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") {
		t.Fatalf("fallback mode changed the primary provider to %s", provider)
	}
	if len(fallbacks) != 1 || fallbacks[0].Provider != schemas.ModelProvider("oMLX-Ultra") || fallbacks[0].Model != "swift_q4" {
		t.Fatalf("fallbacks = %+v, want one mapped Ultra fallback", fallbacks)
	}

	ctx.SetValue(schemas.BifrostContextKeyFallbackIndex, 0)
	if _, _, err := runtime.preLLMHook(ctx, req); err != nil {
		t.Fatalf("primary preLLMHook returned an error: %v", err)
	}
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("primary postLLMHook returned an error: %v", err)
	}

	ctx.SetValue(schemas.BifrostContextKeyFallbackIndex, 1)
	fallbackReq := newChatRequest("oMLX-Ultra", "swift_q4")
	if _, _, err := runtime.preLLMHook(ctx, fallbackReq); err != nil {
		t.Fatalf("fallback preLLMHook returned an error: %v", err)
	}
	now = now.Add(time.Minute)
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("fallback postLLMHook returned an error: %v", err)
	}

	nextReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), nextReq); err != nil {
		t.Fatalf("next preRequestHook returned an error: %v", err)
	}
	_, _, nextFallbacks := nextReq.GetRequestFields()
	if len(nextFallbacks) != 1 || nextFallbacks[0].Provider != schemas.ModelProvider("oMLX-Ultra") {
		t.Fatalf("overflow fallback completion reset idle time; next fallbacks = %+v", nextFallbacks)
	}
}

func TestOverflowMarkerDoesNotLeakIntoLaterFallback(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	ctx := newHookContext()
	req := newChatRequest("oMLX", "swift_q4")
	req.ChatRequest.Fallbacks = []schemas.Fallback{
		{Provider: schemas.ModelProvider("oMLX-Ultra"), Model: "swift_q4"},
	}
	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}

	ctx.SetValue(schemas.BifrostContextKeyFallbackIndex, 0)
	if _, _, err := runtime.preLLMHook(ctx, req); err != nil {
		t.Fatalf("primary preLLMHook returned an error: %v", err)
	}
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("primary postLLMHook returned an error: %v", err)
	}

	ctx.SetValue(schemas.BifrostContextKeyFallbackIndex, 1)
	laterFallback := newChatRequest("oMLX-Ultra", "swift_q4")
	if _, _, err := runtime.preLLMHook(ctx, laterFallback); err != nil {
		t.Fatalf("later preLLMHook returned an error: %v", err)
	}
	now = now.Add(time.Minute)
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("later postLLMHook returned an error: %v", err)
	}

	nextReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), nextReq); err != nil {
		t.Fatalf("next preRequestHook returned an error: %v", err)
	}
	provider, _, _ := nextReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") {
		t.Fatal("later normal Ultra fallback inherited the overflow marker and did not start cooldown")
	}
}

func TestSessionOverrideCancelsUnusedPendingRoute(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	ctx := newHookContext()
	ctx.SetValue(schemas.BifrostContextKeyFallbackIndex, 0)
	req := newChatRequest("oMLX-Ultra", "swift_q4")
	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}

	req.SetProvider(schemas.ModelProvider("oMLX"))
	if _, _, err := runtime.preLLMHook(ctx, req); err != nil {
		t.Fatalf("preLLMHook returned an error: %v", err)
	}
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("postLLMHook returned an error: %v", err)
	}

	nextReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), nextReq); err != nil {
		t.Fatalf("next preRequestHook returned an error: %v", err)
	}
	provider, _, _ := nextReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX-Ultra") {
		t.Fatal("unused Ultra pending marker survived a session override and blocked overflow")
	}
}

func TestTransportCompletionFinishesPendingDirectRequest(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	ctx := newHookContext()
	req := newChatRequest("oMLX-Ultra", "swift_q4")
	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}

	now = now.Add(time.Minute)
	if err := runtime.httpTransportPostHook(ctx); err != nil {
		t.Fatalf("httpTransportPostHook returned an error: %v", err)
	}
	blockedReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), blockedReq); err != nil {
		t.Fatalf("blocked preRequestHook returned an error: %v", err)
	}
	provider, _, _ := blockedReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") {
		t.Fatal("transport completion did not start the direct request cooldown")
	}

	now = now.Add(10 * time.Minute)
	eligibleReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), eligibleReq); err != nil {
		t.Fatalf("eligible preRequestHook returned an error: %v", err)
	}
	provider, _, _ = eligibleReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX-Ultra") {
		t.Fatalf("cooldown did not expire after transport completion; route stayed on %s", provider)
	}
}

func TestRepeatedPreLLMForSameAttemptDoesNotDoubleCount(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	ctx := newHookContext()
	ctx.SetValue(schemas.BifrostContextKeyRequestID, "request-1")
	ctx.SetValue(schemas.BifrostContextKeyFallbackIndex, 0)
	req := newChatRequest("oMLX-Ultra", "swift_q4")
	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if _, _, err := runtime.preLLMHook(ctx, req); err != nil {
			t.Fatalf("preLLMHook call %d returned an error: %v", attempt+1, err)
		}
	}
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("postLLMHook returned an error: %v", err)
	}

	now = now.Add(10 * time.Minute)
	nextReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), nextReq); err != nil {
		t.Fatalf("next preRequestHook returned an error: %v", err)
	}
	provider, _, _ := nextReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX-Ultra") {
		t.Fatal("duplicate pre-hook delivery left a phantom active request after completion")
	}
}

func TestListModelsCompletionDoesNotResetIdleTime(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	config := hookTestConfig("primary")
	config.assumeIdleOnStart = false
	runtime := newPluginRuntime(config, func() time.Time { return now })
	now = now.Add(10 * time.Minute)

	ctx := newHookContext()
	req := &schemas.BifrostRequest{
		RequestType: schemas.ListModelsRequest,
		ListModelsRequest: &schemas.BifrostListModelsRequest{
			Provider: schemas.ModelProvider("oMLX-Ultra"),
		},
	}
	if err := runtime.preRequestHook(ctx, req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}
	if _, _, err := runtime.preLLMHook(ctx, req); err != nil {
		t.Fatalf("preLLMHook returned an error: %v", err)
	}

	now = now.Add(time.Minute)
	if _, _, err := runtime.postLLMHook(ctx, &schemas.BifrostResponse{}, nil); err != nil {
		t.Fatalf("postLLMHook returned an error: %v", err)
	}

	eligible, idle := runtime.tracker.canOverflow("oMLX-Ultra", 10*time.Minute)
	if !eligible {
		t.Fatalf("list models completion reset the idle timer: eligible=%v idle=%s", eligible, idle)
	}
}

func TestPrimaryRedirectRejectsUnsupportedModelMutation(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	runtime.config.rules[0].modelMap = nil
	runtime.config.rules[0].defaultTargetModel = "target-model"
	req := &schemas.BifrostRequest{
		ListModelsRequest: &schemas.BifrostListModelsRequest{
			Provider: schemas.ModelProvider("oMLX"),
		},
	}

	if err := runtime.preRequestHook(newHookContext(), req); err != nil {
		t.Fatalf("preRequestHook returned an error: %v", err)
	}
	provider, model, _ := req.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") || model != "" {
		t.Fatalf("unsupported mutation produced route %s/%q; want original oMLX with no model", provider, model)
	}
}

func TestSourceModelsAllowlistLimitsRedirect(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
	runtime.config.rules[0].sourceModels = []string{"swift_q4"}
	runtime.config.rules[0].defaultTargetModel = "swift_q4"

	unlistedReq := newChatRequest("oMLX", "unlisted-model")
	if err := runtime.preRequestHook(newHookContext(), unlistedReq); err != nil {
		t.Fatalf("unlisted preRequestHook returned an error: %v", err)
	}
	provider, _, _ := unlistedReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX") {
		t.Fatal("model outside source_models was redirected")
	}

	listedReq := newChatRequest("oMLX", "swift_q4")
	if err := runtime.preRequestHook(newHookContext(), listedReq); err != nil {
		t.Fatalf("listed preRequestHook returned an error: %v", err)
	}
	provider, _, _ = listedReq.GetRequestFields()
	if provider != schemas.ModelProvider("oMLX-Ultra") {
		t.Fatal("model inside source_models was not redirected")
	}
}
