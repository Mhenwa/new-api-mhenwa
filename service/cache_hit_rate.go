package service

import (
	"math"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

const tokenChargeGuardCacheHitRateKey = "token_charge_guard_cache_hit_rate"

// cacheHitRateForUsage returns a rate only when the upstream response supplied
// a reliable input-token breakdown. A missing breakdown is deliberately
// different from an explicit zero cached-token count: the former is unknown and
// must not enter the rolling cache-monitoring window.
func cacheHitRateForUsage(relayInfo *relaycommon.RelayInfo, usage *dto.Usage) *float64 {
	if relayInfo == nil || usage == nil || relayInfo.ForcePreConsume {
		return nil
	}
	if relayInfo.GetFinalRequestRelayFormat() == types.RelayFormatOpenAIImage {
		return nil
	}
	switch relayInfo.Request.(type) {
	case *dto.ImageRequest:
		return nil
	}

	billing := usage.BillingUsage
	if billing == nil && (usage.UsageSemantic == "" || usage.UsageSemantic == dto.BillingUsageSemanticOpenAI) {
		// Native OpenAI passthrough does not need a conversion sidecar.
		billing = dto.NewOpenAIChatBillingUsage(usage)
	}
	if billing == nil || !billing.CacheUsageReported() {
		return nil
	}

	var input, cached float64
	switch {
	case billing.ClaudeUsage != nil:
		u := billing.ClaudeUsage
		cacheWrite := float64(max(u.CacheCreationInputTokens, 0))
		if cacheWrite == 0 {
			if u.CacheCreation != nil {
				cacheWrite = float64(max(u.CacheCreation.Ephemeral5mInputTokens, 0)) + float64(max(u.CacheCreation.Ephemeral1hInputTokens, 0))
			} else {
				cacheWrite = float64(max(u.ClaudeCacheCreation5mTokens, 0)) + float64(max(u.ClaudeCacheCreation1hTokens, 0))
			}
		}
		cached = float64(max(u.CacheReadInputTokens, 0))
		input = float64(max(u.InputTokens, 0)) + cached + cacheWrite
	case billing.GeminiUsageMetadata != nil:
		m := billing.GeminiUsageMetadata
		input = float64(max(m.PromptTokenCount, 0)) + float64(max(m.ToolUsePromptTokenCount, 0))
		cached = float64(max(m.CachedContentTokenCount, 0))
	case billing.OpenAIUsage != nil:
		u := billing.OpenAIUsage
		input = float64(max(u.InputTokens, u.PromptTokens, 0))
		cached = float64(max(u.PromptCacheHitTokens, 0))
		if u.InputTokensDetails != nil && (u.InputTokensDetails.CachedTokensPresent || u.InputTokensDetails.CachedTokens != 0) {
			cached = max(cached, float64(u.InputTokensDetails.CachedTokens))
		} else {
			cached = max(cached, float64(u.PromptTokensDetails.CachedTokens))
		}
	}
	if input <= 0 {
		return nil
	}
	if cached < 0 {
		cached = 0
	}
	if cached > input {
		cached = input
	}
	rate := 100 * cached / input
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return nil
	}
	return &rate
}

func setTokenChargeGuardCacheHitRate(c interface{ Set(string, any) }, rate *float64) {
	if c == nil {
		return
	}
	if rate == nil {
		c.Set(tokenChargeGuardCacheHitRateKey, (*float64)(nil))
		return
	}
	c.Set(tokenChargeGuardCacheHitRateKey, *rate)
}

func tokenChargeGuardCacheHitRate(c interface{ Get(string) (any, bool) }) *float64 {
	if c == nil {
		return nil
	}
	value, ok := c.Get(tokenChargeGuardCacheHitRateKey)
	if !ok {
		return nil
	}
	switch rate := value.(type) {
	case float64:
		if !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate >= 0 && rate <= 100 {
			return &rate
		}
	case *float64:
		if rate != nil && !math.IsNaN(*rate) && !math.IsInf(*rate, 0) && *rate >= 0 && *rate <= 100 {
			return rate
		}
	}
	return nil
}

func setCacheHitRateOnContext(c interface{ Set(string, any) }, info *relaycommon.RelayInfo, usage *dto.Usage) {
	setTokenChargeGuardCacheHitRate(c, cacheHitRateForUsage(info, usage))
}

func setRealtimeCacheHitRateOnContext(c interface{ Set(string, any) }, info *relaycommon.RelayInfo, usage *dto.RealtimeUsage) {
	if info == nil || info.ForcePreConsume || usage == nil {
		setTokenChargeGuardCacheHitRate(c, nil)
		return
	}
	// Realtime usage uses the same input/cached-token convention as OpenAI.
	if !usage.InputTokenDetails.CachedTokensPresent {
		setTokenChargeGuardCacheHitRate(c, nil)
		return
	}
	input := max(usage.InputTokens, 0)
	cached := max(usage.InputTokenDetails.CachedTokens, 0)
	if input <= 0 {
		setTokenChargeGuardCacheHitRate(c, nil)
		return
	}
	rate := 100 * float64(min(cached, input)) / float64(input)
	setTokenChargeGuardCacheHitRate(c, &rate)
}

func appendCacheHitRateLogInfo(c interface{ Get(string) (any, bool) }, other *model.LogOther) {
	if rate := tokenChargeGuardCacheHitRate(c); rate != nil {
		other.SetPublic("cache_hit_rate", *rate)
	}
}
