package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/maximhq/bifrost/core/schemas"
)

type pluginRuntime struct {
	config  *pluginConfig
	tracker *idleTracker
}

type pluginContextKey int

const (
	planContextKey    pluginContextKey = 1
	attemptContextKey pluginContextKey = 2
)

type overflowRoute struct {
	provider     string
	model        string
	attemptIndex int
}

type requestPlan struct {
	tracker       *idleTracker
	normalPending *attemptState
	overflow      *overflowRoute
	preserveIdle  bool
}

type requestDecision struct {
	action         string
	reason         string
	ruleName       string
	sourceProvider string
	sourceModel    string
	targetProvider string
	targetModel    string
	idle           time.Duration
	threshold      time.Duration
	direct         int
	hasIdle        bool
	hasThreshold   bool
	hasDirect      bool
	sourceInFlight int
	targetInFlight int
	hasLoad        bool
	sessionID      string
}

func logField(value string) string {
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return strconv.Quote(value)
		}
	}
	return value
}

func formatDecisionRoute(provider, model string) string {
	provider = logField(provider)
	model = logField(model)
	if model == "" {
		return provider
	}
	return provider + "/" + model
}

func isListModelsRequest(req *schemas.BifrostRequest) bool {
	return req != nil && (req.RequestType == schemas.ListModelsRequest || req.ListModelsRequest != nil)
}

func (d requestDecision) message() string {
	var message strings.Builder
	fmt.Fprintf(&message, "idle-overflow decision=%s reason=%s from=%s",
		d.action, d.reason, formatDecisionRoute(d.sourceProvider, d.sourceModel))
	if d.action == "redirect" || d.action == "fallback" {
		fmt.Fprintf(&message, " to=%s", formatDecisionRoute(d.targetProvider, d.targetModel))
	} else if d.targetProvider != "" {
		fmt.Fprintf(&message, " target=%s", formatDecisionRoute(d.targetProvider, d.targetModel))
	}
	if d.ruleName != "" {
		fmt.Fprintf(&message, " rule=%s", logField(d.ruleName))
	}
	if d.hasDirect {
		fmt.Fprintf(&message, " direct=%d", d.direct)
	}
	if d.hasLoad {
		fmt.Fprintf(&message, " source_inflight=%d target_inflight=%d", d.sourceInFlight, d.targetInFlight)
	}
	if d.hasIdle {
		fmt.Fprintf(&message, " idle=%s", d.idle)
	}
	if d.reason == "idle_threshold_not_met" && d.hasThreshold {
		fmt.Fprintf(&message, " threshold=%s", d.threshold)
	}
	if d.sessionID != "" {
		fmt.Fprintf(&message, " session_id=%s", logField(d.sessionID))
	}
	return message.String()
}

// shouldRedirectForLoad projects the incoming request onto the source/target load.
// A target below the requested share is redirected; otherwise the source keeps it.
func shouldRedirectForLoad(fraction float64, sourceInFlight, targetInFlight int) bool {
	if fraction <= 0 {
		return false
	}
	if fraction >= 1 {
		return true
	}
	totalInFlight := sourceInFlight + targetInFlight
	return float64(targetInFlight) < fraction*float64(totalInFlight+1)
}

func newPluginRuntime(config *pluginConfig, now func() time.Time) *pluginRuntime {
	providers := append([]string(nil), config.trackProviders...)
	for _, rule := range config.rules {
		providers = append(providers, rule.sourceProvider, rule.targetProvider)
	}
	return &pluginRuntime{
		config:  config,
		tracker: newIdleTracker(providers, now, config.assumeIdleOnStart),
	}
}

func (r *pluginRuntime) isTargetProvider(provider string) bool {
	for _, rule := range r.config.rules {
		if rule.targetProvider == provider {
			return true
		}
	}
	return false
}

func (r *pluginRuntime) preRequestHook(ctx *schemas.BifrostContext, req *schemas.BifrostRequest) error {
	provider, model, fallbacks := req.GetRequestFields()
	preserveIdle := isListModelsRequest(req)
	sourceProvider := string(provider)
	decision := requestDecision{
		action:         "keep",
		reason:         "untracked_provider",
		sourceProvider: sourceProvider,
		sourceModel:    model,
	}
	defer func() {
		decision.sessionID, _ = ctx.Value(schemas.BifrostContextKeySessionID).(string)
		ctx.Log(schemas.LogLevelInfo, decision.message())
	}()

	providerMatched := false
	modelMatched := false
	var firstBlock *requestDecision

	for _, rule := range r.config.rules {
		if sourceProvider != rule.sourceProvider {
			continue
		}
		providerMatched = true
		if len(rule.sourceModels) > 0 {
			allowed := false
			for _, sourceModel := range rule.sourceModels {
				if model == sourceModel {
					allowed = true
					break
				}
			}
			if !allowed {
				continue
			}
		}
		modelMatched = true
		targetModel := rule.modelMap[model]
		if targetModel == "" {
			targetModel = rule.defaultTargetModel
		}
		if targetModel == "" {
			continue
		}

		ruleDecision := requestDecision{
			action:         "keep",
			reason:         "idle_threshold_not_met",
			ruleName:       rule.name,
			sourceProvider: sourceProvider,
			sourceModel:    model,
			targetProvider: rule.targetProvider,
			targetModel:    targetModel,
			threshold:      rule.idleThreshold,
			hasThreshold:   true,
		}
		var sourceInFlight, targetInFlight int
		if r.config.redirectFraction < 1 {
			sourceInFlight, targetInFlight = r.tracker.inFlightCounts(rule.sourceProvider, rule.targetProvider)
			ruleDecision.sourceInFlight = sourceInFlight
			ruleDecision.targetInFlight = targetInFlight
			ruleDecision.hasLoad = true
		}
		eligible, idle, direct := r.tracker.checkOverflow(rule.targetProvider, rule.idleThreshold)
		ruleDecision.idle = idle
		ruleDecision.hasIdle = true
		if direct > 0 {
			ruleDecision.direct = direct
			ruleDecision.hasDirect = true
			ruleDecision.reason = "target_busy"
		}
		if !eligible {
			if firstBlock == nil {
				blocked := ruleDecision
				firstBlock = &blocked
			}
			continue
		}
		if !shouldRedirectForLoad(r.config.redirectFraction, sourceInFlight, targetInFlight) {
			ruleDecision.reason = "load_ratio_met"
			if firstBlock == nil {
				blocked := ruleDecision
				firstBlock = &blocked
			}
			continue
		}
		redirectReason := "idle"
		if r.config.redirectFraction < 1 {
			redirectReason = "load_ratio"
		}

		route := &overflowRoute{provider: rule.targetProvider, model: targetModel}
		if rule.mode == "fallback" {
			fallbacks = append(fallbacks, schemas.Fallback{
				Provider: schemas.ModelProvider(rule.targetProvider),
				Model:    targetModel,
			})
			req.SetFallbacks(fallbacks)
			route.attemptIndex = len(fallbacks)
			plan := &requestPlan{
				tracker:       r.tracker,
				normalPending: r.tracker.beginNormalPending(sourceProvider),
				overflow:      route,
				preserveIdle:  preserveIdle,
			}
			plan.normalPending.preserveIdle = preserveIdle
			ctx.SetValue(planContextKey, plan)
			ruleDecision.action = "fallback"
			ruleDecision.reason = redirectReason
			decision = ruleDecision
			return nil
		}
		req.SetProvider(schemas.ModelProvider(rule.targetProvider))
		req.SetModel(targetModel)
		actualProvider, actualModel, _ := req.GetRequestFields()
		if actualProvider != schemas.ModelProvider(rule.targetProvider) || actualModel != targetModel {
			req.SetProvider(provider)
			req.SetModel(model)
			ruleDecision.reason = "route_mutation_unsupported"
			if firstBlock == nil {
				blocked := ruleDecision
				firstBlock = &blocked
			}
			continue
		}
		plan := &requestPlan{tracker: r.tracker, overflow: route, preserveIdle: preserveIdle}
		ctx.SetValue(planContextKey, plan)
		ruleDecision.action = "redirect"
		ruleDecision.reason = redirectReason
		decision = ruleDecision
		return nil
	}

	if firstBlock != nil {
		decision = *firstBlock
	} else if !providerMatched {
		switch {
		case r.isTargetProvider(sourceProvider):
			decision.reason = "direct_target"
		case r.tracker.tracks(sourceProvider):
			decision.reason = "tracked_request"
		default:
			decision.reason = "untracked_provider"
		}
	} else if !modelMatched {
		decision.reason = "model_not_allowed"
	} else {
		decision.reason = "no_target_model"
	}

	if r.tracker.tracks(sourceProvider) {
		plan := &requestPlan{
			tracker:       r.tracker,
			normalPending: r.tracker.beginNormalPending(sourceProvider),
			preserveIdle:  preserveIdle,
		}
		plan.normalPending.preserveIdle = preserveIdle
		ctx.SetValue(planContextKey, plan)
	}
	return nil
}

func attemptIdentityFromContext(ctx *schemas.BifrostContext) attemptIdentity {
	requestID, _ := ctx.Value(schemas.BifrostContextKeyRequestID).(string)
	fallbackRequestID, _ := ctx.Value(schemas.BifrostContextKeyFallbackRequestID).(string)
	fallbackIndex, _ := ctx.Value(schemas.BifrostContextKeyFallbackIndex).(int)
	numberOfRetries, _ := ctx.Value(schemas.BifrostContextKeyNumberOfRetries).(int)
	return attemptIdentity{
		requestID:         requestID,
		fallbackRequestID: fallbackRequestID,
		fallbackIndex:     fallbackIndex,
		numberOfRetries:   numberOfRetries,
	}
}

func (r *pluginRuntime) preLLMHook(ctx *schemas.BifrostContext, req *schemas.BifrostRequest) (*schemas.BifrostRequest, *schemas.LLMPluginShortCircuit, error) {
	plan, _ := ctx.Value(planContextKey).(*requestPlan)
	if plan == nil {
		return req, nil, nil
	}
	identity := attemptIdentityFromContext(ctx)
	current, _ := ctx.Value(attemptContextKey).(*attemptState)
	if current != nil {
		if current.identity == identity {
			return req, nil, nil
		}
		if current.phase != attemptFinished {
			current.tracker.finish(current)
		}
	}
	provider, model, _ := req.GetRequestFields()
	fallbackIndex := identity.fallbackIndex
	pending := plan.normalPending
	if pending != nil {
		if fallbackIndex == 0 && string(provider) == pending.provider {
			pending.identity = identity
			plan.tracker.activate(pending)
			ctx.SetValue(attemptContextKey, pending)
			plan.normalPending = nil
			return req, nil, nil
		}
		plan.tracker.cancelPending(pending)
		plan.normalPending = nil
	}
	r.trackActualAttempt(ctx, plan, string(provider), model, fallbackIndex, identity)
	return req, nil, nil
}

func (r *pluginRuntime) trackActualAttempt(ctx *schemas.BifrostContext, plan *requestPlan, provider, model string, fallbackIndex int, identity attemptIdentity) {
	route := plan.overflow
	if route != nil && provider == route.provider && model == route.model && fallbackIndex == route.attemptIndex {
		attempt := plan.tracker.beginOverflow(route.provider)
		attempt.identity = identity
		ctx.SetValue(attemptContextKey, attempt)
		return
	}
	if !plan.tracker.tracks(provider) {
		ctx.ClearValue(attemptContextKey)
		return
	}
	attempt := plan.tracker.beginNormalPending(provider)
	attempt.preserveIdle = plan.preserveIdle
	attempt.identity = identity
	plan.tracker.activate(attempt)
	ctx.SetValue(attemptContextKey, attempt)
}

func (r *pluginRuntime) postLLMHook(ctx *schemas.BifrostContext, resp *schemas.BifrostResponse, bifrostErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError, error) {
	attempt, _ := ctx.Value(attemptContextKey).(*attemptState)
	if attempt != nil {
		streaming := ctx.Value(schemas.BifrostContextKeyStreamStartTime) != nil
		finalChunk, _ := ctx.Value(schemas.BifrostContextKeyStreamEndIndicator).(bool)
		if !streaming || finalChunk || bifrostErr != nil {
			attempt.tracker.finish(attempt)
		}
	}
	return resp, bifrostErr, nil
}

func (r *pluginRuntime) httpTransportPostHook(ctx *schemas.BifrostContext) error {
	plan, _ := ctx.Value(planContextKey).(*requestPlan)
	if plan == nil {
		return nil
	}
	attempt, _ := ctx.Value(attemptContextKey).(*attemptState)
	if attempt != nil {
		attempt.tracker.finish(attempt)
	}
	if plan.normalPending != nil {
		plan.tracker.finish(plan.normalPending)
		plan.normalPending = nil
	}
	ctx.ClearValue(attemptContextKey)
	ctx.ClearValue(planContextKey)
	return nil
}
