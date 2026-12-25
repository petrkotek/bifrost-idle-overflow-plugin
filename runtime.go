package main

import (
	"time"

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

func (r *pluginRuntime) preRequestHook(ctx *schemas.BifrostContext, req *schemas.BifrostRequest) error {
	provider, model, fallbacks := req.GetRequestFields()
	for _, rule := range r.config.rules {
		if provider != schemas.ModelProvider(rule.sourceProvider) {
			continue
		}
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
		targetModel := rule.modelMap[model]
		if targetModel == "" {
			targetModel = rule.defaultTargetModel
		}
		if targetModel == "" {
			continue
		}
		eligible, _ := r.tracker.canOverflow(rule.targetProvider, rule.idleThreshold)
		if !eligible {
			continue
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
				normalPending: r.tracker.beginNormalPending(string(provider)),
				overflow:      route,
			}
			ctx.SetValue(planContextKey, plan)
			return nil
		}
		req.SetProvider(schemas.ModelProvider(rule.targetProvider))
		req.SetModel(targetModel)
		actualProvider, actualModel, _ := req.GetRequestFields()
		if actualProvider != schemas.ModelProvider(rule.targetProvider) || actualModel != targetModel {
			req.SetProvider(provider)
			req.SetModel(model)
			continue
		}
		plan := &requestPlan{tracker: r.tracker, overflow: route}
		ctx.SetValue(planContextKey, plan)
		return nil
	}
	if r.tracker.tracks(string(provider)) {
		plan := &requestPlan{
			tracker:       r.tracker,
			normalPending: r.tracker.beginNormalPending(string(provider)),
		}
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
