# Bifrost idle-overflow plugin

A native Go plugin for Bifrost that redirects eligible requests according to idle state and a target concurrent-load ratio, without letting overflow traffic reset that provider's idle-time baseline.

## Routing behavior

- Idle time is measured from the last finished **direct/non-overflow** request for each tracked provider.
- List-models calls do not reset the idle baseline when they finish.
- A request specifically addressed to the target provider blocks new overflow redirects immediately, including while that request is in flight.
- Overflow redirects resume only when the target has no direct request pending or active and its idle threshold is satisfied.
- Dispatching or completing an overflow request does not update the target's direct-request idle baseline.
- After idle and direct-request eligibility checks, `redirect_fraction` is the desired share of plugin-observed concurrent requests on the source and target providers. Direct and overflow attempts are included, and the incoming request is included in the projection.
- The decision is deterministic: redirect when `target_inflight < redirect_fraction * (source_inflight + target_inflight + 1)`; otherwise keep the source route with `reason=load_ratio_met`. `1` redirects all eligible requests and `0` redirects none. No random draw is used.
- The originally requested provider and the actual dispatched provider are tracked separately.
- State is in memory and is reset by `Init`, `Cleanup`, or a process restart.

Both `primary` route replacement and `fallback` insertion are supported. The implementation currently covers LLM post-hooks, final stream chunks, Bifrost errors, and HTTP transport completion. Realtime/WebSocket, SDK, cancellation, and other deployed completion paths still require target-pipeline verification.

## Request decision logs

Each top-level pre-request hook emits one info-level plugin log entry through `ctx.Log`. Entries contain the decision, reason, original route, and any relevant target/idle details; request payloads are not logged. When Bifrost supplies a session ID, the entry also includes `session_id`; requests without one keep the existing format. Values containing whitespace or control characters are quoted to keep each entry on one line.

```text
idle-overflow decision=redirect reason=idle from=oMLX/swift_q4 to=oMLX-Ultra/swift_q4 rule=max-to-ultra idle=10m0s
idle-overflow decision=redirect reason=load_ratio from=oMLX/swift_q4 to=oMLX-Ultra/swift_q4 rule=max-to-ultra source_inflight=0 target_inflight=0 idle=0s
idle-overflow decision=keep reason=load_ratio_met from=oMLX/swift_q4 target=oMLX-Ultra/swift_q4 rule=max-to-ultra source_inflight=0 target_inflight=1 idle=0s
idle-overflow decision=keep reason=target_busy from=oMLX/swift_q4 target=oMLX-Ultra/swift_q4 rule=max-to-ultra direct=1 idle=2m0s
idle-overflow decision=keep reason=direct_target from=oMLX-Ultra/swift_q4
```

Reason values include `idle`, `load_ratio`, `load_ratio_met`, `target_busy`, `idle_threshold_not_met`, `direct_target`, `tracked_request`, `untracked_provider`, `model_not_allowed`, `no_target_model`, and `route_mutation_unsupported`.

## Native macOS build

Install Go 1.27.4 and Apple's Command Line Tools (`xcode-select --install` if needed), then use the same Go toolchain and CGO settings as the Bifrost host. The reported target uses Go 1.27.4 on Darwin/arm64 with CGO enabled.

```sh
git clone https://github.com/petrkotek/bifrost-idle-overflow-plugin.git
cd bifrost-idle-overflow-plugin
./build.sh
```

The script checks that the build host is Darwin/arm64, runs tests and `go vet`, then produces:

```text
build/idle-overflow-darwin-arm64.so
```

The equivalent manual command is:

```sh
CGO_ENABLED=1 go build -trimpath=true -buildmode=plugin \
  -o build/idle-overflow-darwin-arm64.so .
```

Do not use a Linux `.so` on macOS. Go plugins are operating-system- and architecture-specific, and the host and plugin must have compatible Go toolchains and common dependency versions.

## Configuration

See [`config.example.json`](config.example.json). Pass the JSON object as the plugin's `Init` configuration through Bifrost's custom-plugin configuration mechanism.

```json
{
  "assume_idle_on_start": false,
  "redirect_fraction": 1,
  "track_providers": ["oMLX-Ultra"],
  "rules": [
    {
      "name": "olmx-to-ultra-when-idle",
      "source_provider": "oMLX",
      "target_provider": "oMLX-Ultra",
      "idle_threshold": "10m",
      "mode": "primary",
      "source_models": ["swift_q4"],
      "model_map": {
        "swift_q4": "swift_q4"
      }
    }
  ]
}
```

Set `redirect_fraction` to `0.5` to target half of the plugin-observed source-plus-target concurrent load on the target provider.

### Fields

- `assume_idle_on_start`: when `true`, a target with no observed direct completion is immediately eligible. When `false`, plugin startup is used as the initial baseline and the normal threshold still applies.
- `redirect_fraction`: desired target share of plugin-observed concurrent requests on the rule's source and target providers, from `0` to `1`. The default is `1` (redirect all otherwise eligible requests); `0` disables redirection. Fractional values use deterministic load-based routing rather than random sampling. Values outside that range are rejected.
- `track_providers`: additional providers whose direct requests should be tracked. Rule source and target providers are tracked automatically.
- `rules[].source_provider`: originally requested provider eligible for redirection.
- `rules[].target_provider`: provider whose idle state controls redirection.
- `rules[].idle_threshold`: a Go duration string such as `"10m"`, or a number of seconds.
- `rules[].mode`: `"primary"` replaces the primary route; `"fallback"` preserves the primary and appends a fallback. The default is `"primary"`.
- `rules[].source_models`: optional exact-model allowlist. An empty list allows all source models.
- `rules[].model_map`: exact source-model to target-model mappings.
- `rules[].default_target_model`: optional target model for source models not present in `model_map`. Either `model_map` or this field is required.

The example intentionally restricts redirection to `swift_q4`, the observed model shared by `oMLX` and `oMLX-Ultra`. Adjust the providers, models, threshold, mode, and startup policy for the deployment.

## Required target-host verification

A successful compilation is not proof that Bifrost can load the plugin. Before registering it:

1. Run `go version -m /path/to/bifrost` and `go version -m build/idle-overflow-darwin-arm64.so`; compare the Go version and common module versions.
2. Run `otool -L /path/to/bifrost` and confirm that the host is dynamically linked. A statically linked host cannot load Go plugins.
3. Load this exact `.so` with the target Bifrost Go version using `plugin.Open`, resolve all exports, call `Init` with the intended configuration, exercise the hooks, and call `Cleanup`.
4. Only then register it with Bifrost and test direct-request blocking, overflow idle behavior, streaming completion, and interaction with existing routing plugins.

Cross-built artifacts are not included in this repository. Native target-host loader verification remains required.
