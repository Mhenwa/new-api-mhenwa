package service

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCacheHitRateForUsageDistinguishesUnknownAndExplicitZero(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	unknown := &dto.Usage{BillingUsage: dto.NewOpenAIChatBillingUsage(&dto.Usage{InputTokens: 100})}
	if rate := cacheHitRateForUsage(info, unknown); rate != nil {
		t.Fatalf("missing cache details must be unknown, got %v", *rate)
	}

	knownZero := &dto.Usage{BillingUsage: dto.NewOpenAIChatBillingUsage(&dto.Usage{
		InputTokens:         100,
		PromptTokensDetails: dto.InputTokenDetails{CachedTokensPresent: true},
	})}
	rate := cacheHitRateForUsage(info, knownZero)
	require.NotNil(t, rate)
	require.Equal(t, 0.0, *rate)
}

func TestCacheHitRateForUsageUsesProviderSpecificInputDenominators(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	openAI := &dto.Usage{BillingUsage: dto.NewOpenAIChatBillingUsage(&dto.Usage{
		InputTokens:         100,
		PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 25, CachedTokensPresent: true},
	})}
	openAIRate := cacheHitRateForUsage(info, openAI)
	require.NotNil(t, openAIRate)
	require.InDelta(t, 25, *openAIRate, 0.0001)

	claude := &dto.Usage{BillingUsage: dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{
		InputTokens: 50, CacheReadInputTokens: 20, CacheCreationInputTokens: 10,
	})}
	claudeRate := cacheHitRateForUsage(info, claude)
	require.NotNil(t, claudeRate)
	require.InDelta(t, 25, *claudeRate, 0.0001)

	gemini := &dto.Usage{BillingUsage: dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{
		PromptTokenCount: 100, CachedContentTokenCount: 40,
	})}
	geminiRate := cacheHitRateForUsage(info, gemini)
	require.NotNil(t, geminiRate)
	require.InDelta(t, 40, *geminiRate, 0.0001)
}

func TestCacheHitRateForUsageReadsNativeJSONPresenceAndRejectsEstimates(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	for _, tc := range []struct {
		name string
		json string
		want *float64
	}{
		{name: "missing OpenAI cache details are unknown", json: `{"input_tokens":100}`},
		{name: "explicit zero OpenAI cache report is zero percent", json: `{"input_tokens":100,"input_tokens_details":{"cached_tokens":0}}`, want: common.GetPointer(0.0)},
		{name: "OpenAI cache read ratio", json: `{"input_tokens":100,"input_tokens_details":{"cached_tokens":25}}`, want: common.GetPointer(25.0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var usage dto.Usage
			require.NoError(t, common.Unmarshal([]byte(tc.json), &usage))
			usage.BillingUsage = dto.NewOpenAIResponsesBillingUsage(&usage)
			rate := cacheHitRateForUsage(info, &usage)
			if tc.want == nil {
				require.Nil(t, rate)
				return
			}
			require.NotNil(t, rate)
			require.Equal(t, *tc.want, *rate)
		})
	}

	known := &dto.Usage{BillingUsage: dto.NewOpenAIChatBillingUsage(&dto.Usage{
		InputTokens: 100, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 20, CachedTokensPresent: true},
	})}
	known.BillingUsage.Estimated = true
	require.Nil(t, cacheHitRateForUsage(info, known), "estimated async usage is not authoritative for cache monitoring")
	require.Nil(t, cacheHitRateForUsage(&relaycommon.RelayInfo{ForcePreConsume: true}, known), "provisional async usage is excluded")
	require.Nil(t, cacheHitRateForUsage(&relaycommon.RelayInfo{Request: &dto.ImageRequest{}}, known), "image-token usage does not expose a reliable input cache rate")
}

func TestCacheHitRateMonitorAndLogUseTheSameCalculatedValue(t *testing.T) {
	truncate(t)
	const id = 9633
	seedUser(t, id, 1000000)
	seedToken(t, id, id, "cache-hit-rate-service", 1000000)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", id).Updates(map[string]any{
		"charge_guard_cost_disabled":   true,
		"charge_guard_cache_enabled":   true,
		"charge_guard_cache_window":    1,
		"charge_guard_cache_max":       0,
		"charge_guard_cache_threshold": 50.0,
	}).Error)
	token, err := model.GetTokenById(id)
	require.NoError(t, err)

	var usage dto.Usage
	require.NoError(t, common.Unmarshal([]byte(`{"input_tokens":100,"input_tokens_details":{"cached_tokens":25}}`), &usage))
	usage.BillingUsage = dto.NewOpenAIResponsesBillingUsage(&usage)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("token_charge_guard_epoch", token.ChargeGuardEpoch)
	info := &relaycommon.RelayInfo{TokenId: id, UserId: id, RequestId: fmt.Sprintf("cache-rate-%d", id)}
	setCacheHitRateOnContext(c, info, &usage)

	other := model.NewLogOther()
	appendCacheHitRateLogInfo(c, other)
	require.Equal(t, 25.0, other.Snapshot()["cache_hit_rate"], "the consume log displays the exact value used by monitoring")
	require.NotNil(t, RecordTokenChargeGuard(c, info, 0), "one below-threshold request trips a cache-only window configured with max 0")
	guard, err := model.GetTokenChargeGuard(id)
	require.NoError(t, err)
	require.True(t, guard.Tripped)
}

func TestRealtimeCacheHitRateUsesOnlyReportedAggregateTokens(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{}
	setRealtimeCacheHitRateOnContext(c, info, &dto.RealtimeUsage{
		InputTokens: 100, InputTokenDetails: dto.InputTokenDetails{CachedTokens: 25, CachedTokensPresent: true},
	})
	require.Equal(t, 25.0, *tokenChargeGuardCacheHitRate(c))

	setRealtimeCacheHitRateOnContext(c, info, &dto.RealtimeUsage{
		InputTokens: 100, InputTokenDetails: dto.InputTokenDetails{CachedTokens: 25},
	})
	require.Nil(t, tokenChargeGuardCacheHitRate(c), "positive but unmarked values can be estimates from another upstream response")
}
