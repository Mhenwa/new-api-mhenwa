package dto

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCacheUsagePresenceDistinguishesMissingFromExplicitZero(t *testing.T) {
	t.Parallel()

	var openAI Usage
	require.NoError(t, kitutil.Unmarshal([]byte(`{"input_tokens":100,"input_tokens_details":{"cached_tokens":0}}`), &openAI))
	require.NotNil(t, openAI.InputTokensDetails)
	assert.True(t, openAI.InputTokensDetails.CachedTokensPresent)
	assert.Zero(t, openAI.InputTokensDetails.CachedTokens)

	var missingOpenAI Usage
	require.NoError(t, kitutil.Unmarshal([]byte(`{"input_tokens":100,"input_tokens_details":{}}`), &missingOpenAI))
	require.NotNil(t, missingOpenAI.InputTokensDetails)
	assert.False(t, missingOpenAI.InputTokensDetails.CachedTokensPresent)

	var claude ClaudeUsage
	require.NoError(t, kitutil.Unmarshal([]byte(`{"input_tokens":100,"cache_read_input_tokens":0}`), &claude))
	assert.True(t, claude.HasCacheUsageFields)
	assert.Zero(t, claude.CacheReadInputTokens)

	var gemini GeminiUsageMetadata
	require.NoError(t, kitutil.Unmarshal([]byte(`{"promptTokenCount":100,"cachedContentTokenCount":0}`), &gemini))
	assert.True(t, gemini.HasCachedContentTokenCount)
	assert.Zero(t, gemini.CachedContentTokenCount)
}

func TestCacheUsagePresenceSurvivesUsageMerge(t *testing.T) {
	t.Parallel()

	var first Usage
	require.NoError(t, kitutil.Unmarshal([]byte(`{"input_tokens":100,"input_tokens_details":{"cached_tokens":0}}`), &first))
	merged := MergeUsageNonZero(&Usage{}, &first)
	require.NotNil(t, merged.InputTokensDetails)
	assert.True(t, merged.InputTokensDetails.CachedTokensPresent)
	assert.Zero(t, merged.InputTokensDetails.CachedTokens)

	var firstGemini GeminiUsageMetadata
	require.NoError(t, kitutil.Unmarshal([]byte(`{"promptTokenCount":100,"cachedContentTokenCount":0}`), &firstGemini))
	mergedGemini := MergeGeminiUsageMetadataNonZero(&GeminiUsageMetadata{}, &firstGemini)
	assert.True(t, mergedGemini.HasCachedContentTokenCount)
}

func TestUsageEmbeddedInResponsePreservesResponseFields(t *testing.T) {
	t.Parallel()

	payload := []byte(`{"id":"chatcmpl-fixed","object":"chat.completion","model":"gpt-test","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":0}}}`)
	var response OpenAITextResponse
	require.NoError(t, kitutil.Unmarshal(payload, &response))
	assert.Equal(t, "chatcmpl-fixed", response.Id)
	assert.Equal(t, "gpt-test", response.Model)
	require.Len(t, response.Choices, 1)
	assert.Equal(t, "hello", response.Choices[0].Message.Content)
	assert.Equal(t, 100, response.PromptTokens)
	assert.True(t, response.PromptTokensDetails.CachedTokensPresent)

	var simple SimpleResponse
	require.NoError(t, kitutil.Unmarshal([]byte(`{"error":{"message":"upstream failed"},"usage":{"prompt_tokens":100}}`), &simple))
	require.NotNil(t, simple.GetOpenAIError())
	assert.Equal(t, "upstream failed", simple.GetOpenAIError().Message)
}

func TestCachePresenceDoesNotMakeEmptyUsageAuthoritative(t *testing.T) {
	t.Parallel()

	var claude ClaudeUsage
	require.NoError(t, kitutil.Unmarshal([]byte(`{"cache_read_input_tokens":0}`), &claude))
	assert.Nil(t, NewClaudeMessagesBillingUsage(&claude))

	var gemini GeminiUsageMetadata
	require.NoError(t, kitutil.Unmarshal([]byte(`{"cachedContentTokenCount":0}`), &gemini))
	assert.Nil(t, NewGeminiChatBillingUsage(&gemini))
}

func TestCacheUsageReportedSurvivesBillingSidecarRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		payload string
		build   func(*testing.T, string) *BillingUsage
	}{
		{
			name:    "OpenAI explicit zero",
			payload: `{"input_tokens":100,"input_tokens_details":{"cached_tokens":0}}`,
			build: func(t *testing.T, payload string) *BillingUsage {
				var usage Usage
				require.NoError(t, kitutil.Unmarshal([]byte(payload), &usage))
				return NewOpenAIResponsesBillingUsage(&usage)
			},
		},
		{
			name:    "OpenAI missing cache report",
			payload: `{"input_tokens":100,"input_tokens_details":{}}`,
			build: func(t *testing.T, payload string) *BillingUsage {
				var usage Usage
				require.NoError(t, kitutil.Unmarshal([]byte(payload), &usage))
				return NewOpenAIResponsesBillingUsage(&usage)
			},
		},
		{
			name:    "Claude missing cache read",
			payload: `{"input_tokens":100,"cache_creation":{"ephemeral_5m_input_tokens":20}}`,
			build: func(t *testing.T, payload string) *BillingUsage {
				var usage ClaudeUsage
				require.NoError(t, kitutil.Unmarshal([]byte(payload), &usage))
				return NewClaudeMessagesBillingUsage(&usage)
			},
		},
		{
			name:    "Gemini missing cache count",
			payload: `{"promptTokenCount":100}`,
			build: func(t *testing.T, payload string) *BillingUsage {
				var usage GeminiUsageMetadata
				require.NoError(t, kitutil.Unmarshal([]byte(payload), &usage))
				return NewGeminiChatBillingUsage(&usage)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			billingUsage := test.build(t, test.payload)
			require.NotNil(t, billingUsage)
			wantReported := billingUsage.CacheUsageReported()

			encoded, err := kitutil.Marshal(billingUsage)
			require.NoError(t, err)
			var decoded BillingUsage
			require.NoError(t, kitutil.Unmarshal(encoded, &decoded))
			assert.Equal(t, wantReported, decoded.CacheUsageReported())
		})
	}
}

func TestCacheUsageMergeAllowsLaterExplicitZeroAfterUnknown(t *testing.T) {
	t.Parallel()

	var unknownUsage Usage
	require.NoError(t, kitutil.Unmarshal([]byte(`{"input_tokens":100,"input_tokens_details":{}}`), &unknownUsage))
	unknown := NewOpenAIResponsesBillingUsage(&unknownUsage)
	require.NotNil(t, unknown)
	assert.False(t, unknown.CacheUsageReported())

	var reportedUsage Usage
	require.NoError(t, kitutil.Unmarshal([]byte(`{"input_tokens":100,"input_tokens_details":{"cached_tokens":0}}`), &reportedUsage))
	reported := NewOpenAIResponsesBillingUsage(&reportedUsage)
	require.NotNil(t, reported)
	assert.True(t, reported.CacheUsageReported())

	merged := MergeBillingUsageNonZero(unknown, reported)
	require.NotNil(t, merged)
	assert.True(t, merged.CacheUsageReported())
}

func TestCacheUsageUnmarshalResetsPresenceWhenDestinationIsReused(t *testing.T) {
	t.Parallel()

	var openAI Usage
	require.NoError(t, kitutil.Unmarshal([]byte(`{"input_tokens_details":{"cached_tokens":0}}`), &openAI))
	require.True(t, openAI.InputTokensDetails.CachedTokensPresent)
	require.NoError(t, kitutil.Unmarshal([]byte(`{"input_tokens_details":{}}`), &openAI))
	assert.False(t, openAI.InputTokensDetails.CachedTokensPresent)
	assert.Zero(t, openAI.InputTokensDetails.CachedTokens)

	var claude ClaudeUsage
	require.NoError(t, kitutil.Unmarshal([]byte(`{"cache_read_input_tokens":0}`), &claude))
	assert.True(t, claude.HasCacheUsageFields)
	require.NoError(t, kitutil.Unmarshal([]byte(`{"input_tokens":100}`), &claude))
	assert.False(t, claude.HasCacheUsageFields)
	assert.Zero(t, claude.CacheReadInputTokens)

	var gemini GeminiUsageMetadata
	require.NoError(t, kitutil.Unmarshal([]byte(`{"cachedContentTokenCount":0}`), &gemini))
	assert.True(t, gemini.HasCachedContentTokenCount)
	require.NoError(t, kitutil.Unmarshal([]byte(`{"promptTokenCount":100}`), &gemini))
	assert.False(t, gemini.HasCachedContentTokenCount)
	assert.Zero(t, gemini.CachedContentTokenCount)
}
