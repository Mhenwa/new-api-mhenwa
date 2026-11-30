package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenAutoGroupsRoundTripThroughRedisHashCache(t *testing.T) {
	useUserCacheMiniRedis(t)
	token := Token{
		Id:                       42,
		UserId:                   7,
		Key:                      "token-auto-groups-cache-key",
		Name:                     "auto-cache",
		Group:                    "auto",
		AutoGroups:               `["vip","default"]`,
		AutoGroupTimeoutSeconds:  60,
		AutoGroupAffinitySeconds: 300,
	}

	require.NoError(t, cacheSetTokenForTest(token))
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, token.AutoGroups, cached.AutoGroups)
	assert.Equal(t, token.AutoGroupTimeoutSeconds, cached.AutoGroupTimeoutSeconds)
	assert.Equal(t, token.AutoGroupAffinitySeconds, cached.AutoGroupAffinitySeconds)
	groups, err := cached.GetAutoGroups()
	require.NoError(t, err)
	assert.Equal(t, []string{"vip", "default"}, groups)
}

func TestTokenAllowUserQuotaQueryRoundTripsThroughRedisHashCache(t *testing.T) {
	server := useUserCacheMiniRedis(t)
	token := Token{Id: 43, UserId: 7, Key: "token-user-quota-cache-key", Name: "user-quota-cache", AllowUserQuotaQuery: true}

	initialized, err := cacheInitToken(token)
	require.NoError(t, err)
	require.Equal(t, 1, initialized)
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.True(t, cached.AllowUserQuotaQuery)
	assert.Positive(t, server.TTL(getTokenCacheKey(token.Key)))
}

func TestTokenUpdateSynchronouslyNarrowsPreheatedAutoGroupsCache(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	token := Token{
		UserId:                   7,
		Key:                      "token-auto-groups-update-cache-key",
		Name:                     "auto-cache-update",
		Status:                   common.TokenStatusEnabled,
		ExpiredTime:              -1,
		UnlimitedQuota:           true,
		Group:                    "auto",
		CrossGroupRetry:          true,
		AutoGroups:               `["default","vip"]`,
		AutoGroupTimeoutSeconds:  60,
		AutoGroupAffinitySeconds: 300,
	}
	require.NoError(t, token.Insert())
	require.NoError(t, cacheSetTokenForTest(token))

	preheated, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.JSONEq(t, `["default","vip"]`, preheated.AutoGroups)

	require.NoError(t, token.SetAutoGroups([]string{"vip"}))
	token.AutoGroupTimeoutSeconds, token.AutoGroupAffinitySeconds = 120, 600
	require.NoError(t, token.Update())
	// Update 是限制性变更：写库前删除缓存并设置 fence。缓存不再提供旧的
	// 宽分组值，下一次读取必须看到收紧后的分组。
	_, cacheErr := cacheGetTokenByKey(token.Key)
	require.Error(t, cacheErr, "the pre-update cache entry must be invalidated")
	reloaded, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.JSONEq(t, `["vip"]`, reloaded.AutoGroups)
	assert.Equal(t, 120, reloaded.AutoGroupTimeoutSeconds)
	assert.Equal(t, 600, reloaded.AutoGroupAffinitySeconds)
}

func TestTokenAutoGroupTimingCacheMACRejectsTamperingAndPreservesQuota(t *testing.T) {
	useUserCacheMiniRedis(t)
	token := Token{Id: 44, UserId: 7, Key: "auto-timing-integrity-fixture", Group: "auto", AutoGroupTimeoutSeconds: 60, AutoGroupAffinitySeconds: 300, RemainQuota: 100}
	require.NoError(t, cacheSetTokenForTest(token))
	result, err := cacheTryReserveTokenQuota(token.Id, token.Key, 70)
	require.NoError(t, err)
	require.Equal(t, cacheQuotaOK, result)
	for _, field := range []string{"AutoGroupTimeoutSeconds", "AutoGroupAffinitySeconds"} {
		require.NoError(t, common.RDB.HSet(t.Context(), getTokenCacheKey(token.Key), field, 0).Err())
		_, err := cacheGetTokenByKey(token.Key)
		require.Error(t, err, "timing changes must not bypass the signed policy")
		_, err = cacheInitToken(token)
		require.NoError(t, err)
		cached, err := cacheGetTokenByKey(token.Key)
		require.NoError(t, err)
		assert.Equal(t, 60, cached.AutoGroupTimeoutSeconds)
		assert.Equal(t, 300, cached.AutoGroupAffinitySeconds)
		assert.Equal(t, 30, cached.RemainQuota)
		assert.Equal(t, 70, cached.UsedQuota)
	}
}

func TestTokenLegacyAutoGroupTimingCacheDefaultsRemainZero(t *testing.T) {
	useUserCacheMiniRedis(t)
	token := Token{Id: 45, UserId: 7, Key: "legacy-auto-timing-cache-fixture", Group: "auto", CrossGroupRetry: true}
	require.NoError(t, cacheSetTokenForTest(token))
	require.NoError(t, common.RDB.HDel(t.Context(), getTokenCacheKey(token.Key), "AutoGroupTimeoutSeconds", "AutoGroupAffinitySeconds").Err())
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Zero(t, cached.AutoGroupTimeoutSeconds)
	assert.Zero(t, cached.AutoGroupAffinitySeconds)
	assert.True(t, cached.CrossGroupRetry)
	require.NoError(t, cached.ValidateAutoGroupTiming())
}

// cacheSetTokenForTest 以测试身份写入完整 token 缓存（含额度字段），
// 模拟“已水合”的缓存状态。
func cacheSetTokenForTest(token Token) error {
	_, err := cacheInitToken(token)
	return err
}
