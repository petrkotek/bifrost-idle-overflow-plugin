package main

import (
	"strings"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

func newLoggingContext(t *testing.T) (*schemas.BifrostContext, *schemas.BifrostContext) {
	t.Helper()
	root := newHookContext()
	name := "idle-overflow"
	scoped := root.WithPluginScope(&name)
	t.Cleanup(scoped.ReleasePluginScope)
	return root, scoped
}

func requireSinglePluginLog(t *testing.T, root *schemas.BifrostContext) string {
	t.Helper()
	logs := root.GetPluginLogs()
	if len(logs) != 1 {
		t.Fatalf("plugin logs = %+v, want exactly one entry", logs)
	}
	entry := logs[0]
	if entry.PluginName != "idle-overflow" || entry.Level != schemas.LogLevelInfo {
		t.Fatalf("log entry = %+v, want idle-overflow info entry", entry)
	}
	return entry.Message
}

func TestPreRequestLogsRedirectDecision(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		mode   string
		action string
	}{
		{mode: "primary", action: "redirect"},
		{mode: "fallback", action: "fallback"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			runtime := newPluginRuntime(hookTestConfig(test.mode), func() time.Time { return now })
			root, ctx := newLoggingContext(t)
			req := newChatRequest("oMLX", "swift_q4")

			if err := runtime.preRequestHook(ctx, req); err != nil {
				t.Fatalf("preRequestHook returned an error: %v", err)
			}

			got := requireSinglePluginLog(t, root)
			want := "idle-overflow decision=" + test.action + " reason=idle from=oMLX/swift_q4 to=oMLX-Ultra/swift_q4 rule=max-to-ultra idle=0s"
			if got != want {
				t.Fatalf("log = %q, want %q", got, want)
			}
		})
	}
}

func TestPreRequestLogsSessionID(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name       string
		sessionID  string
		wantSuffix string
	}{
		{
			name:       "present",
			sessionID:  "conversation-123",
			wantSuffix: " session_id=conversation-123",
		},
		{
			name:       "escaped",
			sessionID:  "conversation\nforged",
			wantSuffix: ` session_id="conversation\nforged"`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime := newPluginRuntime(hookTestConfig("primary"), func() time.Time { return now })
			root, ctx := newLoggingContext(t)
			ctx.SetValue(schemas.BifrostContextKeySessionID, test.sessionID)
			req := newChatRequest("oMLX", "swift_q4")

			if err := runtime.preRequestHook(ctx, req); err != nil {
				t.Fatalf("preRequestHook returned an error: %v", err)
			}

			got := requireSinglePluginLog(t, root)
			want := "idle-overflow decision=redirect reason=idle from=oMLX/swift_q4 to=oMLX-Ultra/swift_q4 rule=max-to-ultra idle=0s" + test.wantSuffix
			if got != want {
				t.Fatalf("log = %q, want %q", got, want)
			}
		})
	}
}

func TestPreRequestLogsKeepReasons(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	idleConfig := hookTestConfig("primary")
	idleConfig.assumeIdleOnStart = false
	trackedConfig := hookTestConfig("primary")
	trackedConfig.trackProviders = []string{"other"}

	tests := []struct {
		name    string
		config  *pluginConfig
		request func() *schemas.BifrostRequest
		prepare func(*testing.T, *pluginRuntime)
		want    string
	}{
		{
			name:   "direct target",
			config: hookTestConfig("primary"),
			request: func() *schemas.BifrostRequest {
				return newChatRequest("oMLX-Ultra", "swift_q4")
			},
			want: "idle-overflow decision=keep reason=direct_target from=oMLX-Ultra/swift_q4",
		},
		{
			name:   "untracked provider",
			config: hookTestConfig("primary"),
			request: func() *schemas.BifrostRequest {
				return newChatRequest("other", "model")
			},
			want: "idle-overflow decision=keep reason=untracked_provider from=other/model",
		},
		{
			name:   "tracked provider",
			config: trackedConfig,
			request: func() *schemas.BifrostRequest {
				return newChatRequest("other", "model")
			},
			want: "idle-overflow decision=keep reason=tracked_request from=other/model",
		},
		{
			name:   "model not allowed",
			config: hookTestConfig("primary"),
			request: func() *schemas.BifrostRequest {
				return newChatRequest("oMLX", "unlisted-model")
			},
			prepare: func(_ *testing.T, runtime *pluginRuntime) {
				runtime.config.rules[0].sourceModels = []string{"swift_q4"}
			},
			want: "idle-overflow decision=keep reason=model_not_allowed from=oMLX/unlisted-model",
		},
		{
			name:   "missing target model",
			config: hookTestConfig("primary"),
			request: func() *schemas.BifrostRequest {
				return newChatRequest("oMLX", "swift_q4")
			},
			prepare: func(_ *testing.T, runtime *pluginRuntime) {
				runtime.config.rules[0].modelMap = nil
			},
			want: "idle-overflow decision=keep reason=no_target_model from=oMLX/swift_q4",
		},
		{
			name:   "idle threshold not met",
			config: idleConfig,
			request: func() *schemas.BifrostRequest {
				return newChatRequest("oMLX", "swift_q4")
			},
			want: "idle-overflow decision=keep reason=idle_threshold_not_met from=oMLX/swift_q4 target=oMLX-Ultra/swift_q4 rule=max-to-ultra idle=0s threshold=10m0s",
		},
		{
			name:   "target busy",
			config: hookTestConfig("primary"),
			request: func() *schemas.BifrostRequest {
				return newChatRequest("oMLX", "swift_q4")
			},
			prepare: func(t *testing.T, runtime *pluginRuntime) {
				t.Helper()
				if err := runtime.preRequestHook(newHookContext(), newChatRequest("oMLX-Ultra", "swift_q4")); err != nil {
					t.Fatalf("direct preRequestHook returned an error: %v", err)
				}
			},
			want: "idle-overflow decision=keep reason=target_busy from=oMLX/swift_q4 target=oMLX-Ultra/swift_q4 rule=max-to-ultra direct=1 idle=0s",
		},
		{
			name:   "route mutation unsupported",
			config: hookTestConfig("primary"),
			request: func() *schemas.BifrostRequest {
				return &schemas.BifrostRequest{
					ListModelsRequest: &schemas.BifrostListModelsRequest{Provider: schemas.ModelProvider("oMLX")},
				}
			},
			prepare: func(_ *testing.T, runtime *pluginRuntime) {
				runtime.config.rules[0].modelMap = nil
				runtime.config.rules[0].defaultTargetModel = "target-model"
			},
			want: "idle-overflow decision=keep reason=route_mutation_unsupported from=oMLX target=oMLX-Ultra/target-model rule=max-to-ultra idle=0s",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime := newPluginRuntime(test.config, func() time.Time { return now })
			if test.prepare != nil {
				test.prepare(t, runtime)
			}
			root, ctx := newLoggingContext(t)
			req := test.request()

			if err := runtime.preRequestHook(ctx, req); err != nil {
				t.Fatalf("preRequestHook returned an error: %v", err)
			}

			got := requireSinglePluginLog(t, root)
			if got != test.want {
				t.Fatalf("log = %q, want %q", got, test.want)
			}
		})
	}
}

func TestDecisionLogEscapesWhitespaceAndControlCharacters(t *testing.T) {
	decision := requestDecision{
		action:         "keep",
		reason:         "untracked_provider",
		sourceProvider: "oMLX\nforged",
		sourceModel:    "model with spaces",
		ruleName:       "rule\r\nforged",
	}

	message := decision.message()
	if strings.ContainsAny(message, "\r\n") {
		t.Fatalf("log contains a raw line break: %q", message)
	}
	if !strings.Contains(message, `from="oMLX\nforged"/"model with spaces"`) {
		t.Fatalf("log does not quote the source route: %q", message)
	}
	if !strings.Contains(message, `rule="rule\r\nforged"`) {
		t.Fatalf("log does not quote the rule name: %q", message)
	}
}
