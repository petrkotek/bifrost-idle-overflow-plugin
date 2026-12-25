package main

import (
	"sync"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

var (
	runtimeMu     sync.RWMutex
	activeRuntime *pluginRuntime
)

func main() {}

func GetName() string {
	return "idle-overflow"
}

func Init(config any) error {
	parsed, err := parseConfig(config)
	if err != nil {
		return err
	}
	runtime := newPluginRuntime(parsed, time.Now)
	runtimeMu.Lock()
	activeRuntime = runtime
	runtimeMu.Unlock()
	return nil
}

func Cleanup() error {
	runtimeMu.Lock()
	activeRuntime = nil
	runtimeMu.Unlock()
	return nil
}

func getActiveRuntime() *pluginRuntime {
	runtimeMu.RLock()
	defer runtimeMu.RUnlock()
	return activeRuntime
}

func PreRequestHook(ctx *schemas.BifrostContext, req *schemas.BifrostRequest) error {
	runtime := getActiveRuntime()
	if runtime == nil {
		return nil
	}
	return runtime.preRequestHook(ctx, req)
}

func PreLLMHook(ctx *schemas.BifrostContext, req *schemas.BifrostRequest) (*schemas.BifrostRequest, *schemas.LLMPluginShortCircuit, error) {
	runtime := getActiveRuntime()
	if runtime == nil {
		return req, nil, nil
	}
	return runtime.preLLMHook(ctx, req)
}

func PostLLMHook(ctx *schemas.BifrostContext, resp *schemas.BifrostResponse, bifrostErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError, error) {
	runtime := getActiveRuntime()
	if runtime == nil {
		return resp, bifrostErr, nil
	}
	return runtime.postLLMHook(ctx, resp, bifrostErr)
}

func HTTPTransportPostHook(ctx *schemas.BifrostContext, req *schemas.HTTPRequest, resp *schemas.HTTPResponse) error {
	runtime := getActiveRuntime()
	if runtime == nil {
		return nil
	}
	return runtime.httpTransportPostHook(ctx)
}
