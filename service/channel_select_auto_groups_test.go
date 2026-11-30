package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/relaytrace"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelSelectAutoGroupsTest(t *testing.T) *gorm.DB {
	t.Helper()

	originalDB := model.DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalRetryTimes := common.RetryTimes
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	originalMaxTokenAutoGroups := setting.GetMaxTokenAutoGroups()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	model.DB = db
	common.MemoryCacheEnabled = true
	common.RetryTimes = 0

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":2}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))

	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.RetryTimes = originalRetryTimes
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMaxTokenAutoGroups)))

		if originalMemoryCacheEnabled && originalDB != nil &&
			originalDB.Migrator().HasTable(&model.Channel{}) && originalDB.Migrator().HasTable(&model.Ability{}) {
			model.InitChannelCache()
		}
		sqlDB, err := db.DB()
		if err == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	return db
}

func newAutoGroupRoutingTestContext(t *testing.T, body string, userID, tokenID int) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	common.SetContextKey(c, constant.ContextKeyUserId, userID)
	common.SetContextKey(c, constant.ContextKeyTokenId, tokenID)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "auto")
	common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(c, constant.ContextKeyTokenAutoGroupTimeoutSeconds, 60)
	common.SetContextKey(c, constant.ContextKeyTokenAutoGroupAffinitySeconds, 300)
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	return c
}

func disableAutoGroupRedisForTest(t *testing.T) {
	t.Helper()
	previous := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previous })
}

func TestAutoGroupRoutingVisitsEachGroupTwiceWithoutLegacyRetryBudget(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const modelName = "two-round-auto-model"
	createChannelSelectAutoGroupsChannel(t, db, 2201, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2202, "default", modelName)
	model.InitChannelCache()
	c := newAutoGroupRoutingTestContext(t, `{"messages":[{"role":"user","content":"unique-two-round"}]}`, 201, 301)
	routing := EnsureAutoGroupRouting(c, modelName)
	require.NotNil(t, routing)
	param := &RetryParam{Ctx: c, TokenGroup: "auto", ModelName: modelName}
	for _, expected := range []string{"vip", "default", "vip", "default"} {
		channel, group, err := CacheGetRandomSatisfiedChannel(param)
		require.NoError(t, err)
		require.NotNil(t, channel)
		assert.Equal(t, expected, group)
		assert.Equal(t, expected, routing.CurrentGroup())
		routing.Advance(types.NewOpenAIError(errors.New("supplier unavailable"), types.ErrorCodeBadResponseStatusCode, http.StatusServiceUnavailable))
	}
	assert.True(t, routing.Exhausted())
	_, _, err := CacheGetRandomSatisfiedChannel(param)
	require.Error(t, err)
	message := routing.FinalError(c).Error()
	assert.Contains(t, message, "All available groups failed")
	assert.Contains(t, message, "supplier unavailable")
	assert.Contains(t, message, "所有可用分组均失败")
	assert.Less(t, strings.Index(message, "All available groups failed"), strings.Index(message, "所有可用分组均失败"))
}

func TestAutoGroupRoutingSkipsUnavailableLastGroupAndRetainsItsFailure(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const modelName = "unavailable-last-auto-model"
	createChannelSelectAutoGroupsChannel(t, db, 2211, "vip", modelName)
	model.InitChannelCache()
	c := newAutoGroupRoutingTestContext(t, `{}`, 202, 302)
	routing := EnsureAutoGroupRouting(c, modelName)
	for range 2 {
		channel, group, err := routing.SelectNextAvailableChannel(c, modelName, nil)
		require.NoError(t, err)
		require.NotNil(t, channel)
		assert.Equal(t, "vip", group)
		routing.Advance(types.NewOpenAIError(errors.New("first group failure"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway))
	}
	_, _, err := routing.SelectNextAvailableChannel(c, modelName, nil)
	require.Error(t, err)
	message := routing.FinalError(c).Error()
	assert.Contains(t, message, "No available channel")
	assert.NotContains(t, message, "first group failure")
}

func TestAutoGroupRoutingExplicitAffinityIsScopedAndStartsSecondRoundAtFirstGroup(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const body = `{"prompt_cache_key":"routing-explicit-scope","messages":[{"role":"user","content":"hello"}]}`
	seed := newAutoGroupRoutingTestContext(t, body, 203, 303)
	routing := EnsureAutoGroupRouting(seed, "scoped-auto-model")
	routing.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
	routing.RememberSuccess(seed, &relaycommon.RelayInfo{UsingGroup: "default"})

	for _, tc := range []struct {
		name        string
		user, token int
		model       string
		want        string
	}{
		{"same identity", 203, 303, "scoped-auto-model", "default"},
		{"other user", 204, 303, "scoped-auto-model", "vip"},
		{"other token", 203, 304, "scoped-auto-model", "vip"},
		{"other model", 203, 303, "other-model", "vip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newAutoGroupRoutingTestContext(t, body, tc.user, tc.token)
			got := EnsureAutoGroupRouting(c, tc.model)
			require.NotNil(t, got)
			assert.Equal(t, tc.want, got.CurrentGroup())
			if tc.want == "default" {
				assert.True(t, got.Advance(types.NewError(errors.New("failed"), types.ErrorCodeBadResponse)))
				assert.Equal(t, "vip", got.CurrentGroup())
			}
		})
	}
}

func TestAutoGroupRoutingHistoryRequiresStrictVerifiedPrefix(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	first := `{"messages":[{"role":"user","content":"history-routing-anchor"}]}`
	seed := newAutoGroupRoutingTestContext(t, first, 205, 305)
	routing := EnsureAutoGroupRouting(seed, "history-auto-model")
	routing.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
	routing.RememberSuccess(seed, &relaycommon.RelayInfo{UsingGroup: "default"})
	for _, tc := range []struct{ name, body, want string }{
		{"extension", `{"messages":[{"content":"history-routing-anchor","role":"user"},{"role":"assistant","content":"answer"},{"role":"user","content":"next"}]}`, "default"},
		{"same request is independent", first, "vip"},
		{"different prefix", `{"messages":[{"role":"user","content":"another-anchor"},{"role":"assistant","content":"answer"},{"role":"user","content":"next"}]}`, "vip"},
		{"different system", `{"system":"different","messages":[{"role":"user","content":"history-routing-anchor"},{"role":"assistant","content":"answer"},{"role":"user","content":"next"}]}`, "vip"},
		{"no assistant turn", `{"messages":[{"role":"user","content":"history-routing-anchor"},{"role":"user","content":"unrelated request"}]}`, "vip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newAutoGroupRoutingTestContext(t, tc.body, 205, 305)
			assert.Equal(t, tc.want, EnsureAutoGroupRouting(c, "history-auto-model").CurrentGroup())
		})
	}
}

func TestAutoGroupRoutingAffinityExpiresAndPolicyChangesInvalidateIt(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	clock := time.Date(2026, 11, 29, 1, 0, 0, 123000, time.UTC)
	previousClock := autoGroupAffinityNow
	autoGroupAffinityNow = func() time.Time { return clock }
	t.Cleanup(func() { autoGroupAffinityNow = previousClock })
	const body = `{"prompt_cache_key":"routing-expiration"}`
	seed := newAutoGroupRoutingTestContext(t, body, 208, 308)
	routing := EnsureAutoGroupRouting(seed, "expiry-auto-model")
	routing.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
	routing.RememberSuccess(seed, &relaycommon.RelayInfo{UsingGroup: "default"})
	before := newAutoGroupRoutingTestContext(t, body, 208, 308)
	assert.Equal(t, "default", EnsureAutoGroupRouting(before, "expiry-auto-model").CurrentGroup())
	changed := newAutoGroupRoutingTestContext(t, body, 208, 308)
	common.SetContextKey(changed, constant.ContextKeyTokenAutoGroupTimeoutSeconds, 61)
	assert.Equal(t, "vip", EnsureAutoGroupRouting(changed, "expiry-auto-model").CurrentGroup())
	clock = clock.Add(301 * time.Second)
	after := newAutoGroupRoutingTestContext(t, body, 208, 308)
	assert.Equal(t, "vip", EnsureAutoGroupRouting(after, "expiry-auto-model").CurrentGroup())
}

func TestAutoGroupRoutingMetadataUserIDAloneDoesNotCorrelate(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const body = `{"metadata":{"user_id":"shared-client-user"}}`
	seed := newAutoGroupRoutingTestContext(t, body, 209, 309)
	routing := EnsureAutoGroupRouting(seed, "metadata-auto-model")
	routing.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
	routing.RememberSuccess(seed, &relaycommon.RelayInfo{UsingGroup: "default"})
	verify := newAutoGroupRoutingTestContext(t, body, 209, 309)
	assert.Equal(t, "vip", EnsureAutoGroupRouting(verify, "metadata-auto-model").CurrentGroup())
}

func TestAutoGroupRoutingRedisOutageIsAnIndependentRequest(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const body = `{"prompt_cache_key":"routing-cache-outage"}`
	seed := newAutoGroupRoutingTestContext(t, body, 210, 310)
	routing := EnsureAutoGroupRouting(seed, "outage-auto-model")
	routing.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
	routing.RememberSuccess(seed, &relaycommon.RelayInfo{UsingGroup: "default"})
	previousRedis := common.RDB
	common.RedisEnabled, common.RDB = true, nil
	t.Cleanup(func() { common.RDB = previousRedis })
	verify := newAutoGroupRoutingTestContext(t, body, 210, 310)
	assert.Equal(t, "vip", EnsureAutoGroupRouting(verify, "outage-auto-model").CurrentGroup())
}

func TestAutoGroupRoutingRedisCASPreservesStartOrderAndHistoryHead(t *testing.T) {
	address := os.Getenv("NEW_API_AUTO_GROUP_ROUTING_TEST_REDIS")
	if address == "" {
		t.Skip("set NEW_API_AUTO_GROUP_ROUTING_TEST_REDIS to an isolated loopback Redis")
	}
	host, _, err := net.SplitHostPort(address)
	require.NoError(t, err)
	require.Contains(t, []string{"127.0.0.1", "::1", "localhost"}, host, "integration tests must not connect to production Redis")
	client := redis.NewClient(&redis.Options{Addr: address})
	require.NoError(t, client.Ping(context.Background()).Err())
	previousClient, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	key := "new-api:auto_group_affinity:v1:test:" + t.Name()
	t.Cleanup(func() {
		_ = client.Del(context.Background(), key).Err()
		_ = client.Close()
		common.RDB, common.RedisEnabled = previousClient, previousEnabled
	})
	_, olderVersion, _, err := beginAutoGroupAffinity(key)
	require.NoError(t, err)
	_, newerVersion, now, err := beginAutoGroupAffinity(key)
	require.NoError(t, err)
	require.Greater(t, newerVersion, olderVersion)
	require.Positive(t, now)
	require.NoError(t, rememberAutoGroupAffinity(key, autoGroupBinding{Version: newerVersion, Group: "default"}, 0, false, 300*time.Second))
	require.NoError(t, rememberAutoGroupAffinity(key, autoGroupBinding{Version: olderVersion, Group: "vip"}, 0, false, 300*time.Second))
	binding, leftVersion, _, err := beginAutoGroupAffinity(key)
	require.NoError(t, err)
	assert.Equal(t, "default", binding.Group)
	assert.Equal(t, newerVersion, binding.Version, "Redis Lua/JSON must preserve microsecond ordering exactly")
	assert.Positive(t, binding.SucceededAt)
	_, rightVersion, _, err := beginAutoGroupAffinity(key)
	require.NoError(t, err)
	require.NoError(t, rememberAutoGroupAffinity(key, autoGroupBinding{Version: leftVersion, Group: "vip", HistoryHash: autoGroupFingerprint("left"), HistoryCount: 3}, binding.Version, true, 300*time.Second))
	require.NoError(t, rememberAutoGroupAffinity(key, autoGroupBinding{Version: rightVersion, Group: "default", HistoryHash: autoGroupFingerprint("right"), HistoryCount: 3}, binding.Version, true, 300*time.Second))
	head, _, _, err := beginAutoGroupAffinity(key)
	require.NoError(t, err)
	assert.Equal(t, leftVersion, head.Version, "a sibling completion cannot replace an already advanced history head")
	assert.Equal(t, "vip", head.Group)
}

func TestAutoGroupRoutingOlderCompletionCannotReplaceNewerSuccess(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const body = `{"prompt_cache_key":"routing-completion-order"}`
	olderContext := newAutoGroupRoutingTestContext(t, body, 206, 306)
	older := EnsureAutoGroupRouting(olderContext, "order-auto-model")
	newerContext := newAutoGroupRoutingTestContext(t, body, 206, 306)
	newer := EnsureAutoGroupRouting(newerContext, "order-auto-model")
	newer.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
	newer.RememberSuccess(newerContext, &relaycommon.RelayInfo{UsingGroup: "default"})
	older.RememberSuccess(olderContext, &relaycommon.RelayInfo{UsingGroup: "vip"})
	verify := newAutoGroupRoutingTestContext(t, body, 206, 306)
	assert.Equal(t, "default", EnsureAutoGroupRouting(verify, "order-auto-model").CurrentGroup())
}

func TestAutoGroupRoutingLegacyAndFixedGroupStayDisabled(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	legacy := newAutoGroupRoutingTestContext(t, `{}`, 207, 307)
	common.SetContextKey(legacy, constant.ContextKeyTokenAutoGroupTimeoutSeconds, 0)
	assert.Nil(t, EnsureAutoGroupRouting(legacy, "model"))
	fixed := newAutoGroupRoutingTestContext(t, `{}`, 207, 307)
	common.SetContextKey(fixed, constant.ContextKeyTokenGroup, "vip")
	common.SetContextKey(fixed, constant.ContextKeyUsingGroup, "vip")
	assert.Nil(t, EnsureAutoGroupRouting(fixed, "model"))
}

func TestAutoGroupRoutingHardPinWinsBeforeAutomaticPolicy(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const modelName = "pinned-auto-model"
	createChannelSelectAutoGroupsChannel(t, db, 2251, "default", modelName)
	model.InitChannelCache()
	c := newAutoGroupRoutingTestContext(t, `{}`, 211, 311)
	GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: 2251, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
	assert.Nil(t, EnsureAutoGroupRouting(c, modelName))
	channel, _, selectErr := SelectChannelForRequest(c, modelName, &RetryParam{Ctx: c, TokenGroup: "auto", ModelName: modelName})
	require.Nil(t, selectErr)
	require.NotNil(t, channel)
	assert.Equal(t, 2251, channel.Id)
	assert.Nil(t, AutoGroupRoutingFromContext(c))
}

func TestAutoGroupRoutingResponseAliasOnlyUsesTheSuccessfulLastAttempt(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	for _, tc := range []struct {
		name, finalResponse, previous string
		want                          string
	}{
		{"successful ID", `{"id":"resp_auto_success","status":"completed"}`, "resp_auto_success", "default"},
		{"prior failed ID", `{"status":"completed"}`, "resp_auto_failed", "vip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seed := newAutoGroupRoutingTestContext(t, `{"input":"hello"}`, 212, 312)
			seed.Request.URL.Path = "/v1/responses"
			trace := relaytrace.New("auto-alias", "", "test", http.MethodPost, "/v1/responses", "127.0.0.1", nil)
			seed.Request = seed.Request.WithContext(relaytrace.WithContext(seed.Request.Context(), trace))
			trace.BeginAttempt(0, http.MethodPost, "https://example.test/v1/responses", "http").ObserveSSE(`{"type":"response.failed","response":{"id":"resp_auto_failed"}}`)
			trace.BeginAttempt(0, http.MethodPost, "https://example.test/v1/responses", "http").ObserveSSE(tc.finalResponse)
			routing := EnsureAutoGroupRouting(seed, "alias-auto-model")
			routing.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
			routing.RememberSuccess(seed, &relaycommon.RelayInfo{UsingGroup: "default"})
			verify := newAutoGroupRoutingTestContext(t, fmt.Sprintf(`{"previous_response_id":%q,"input":"next"}`, tc.previous), 212, 312)
			verify.Request.URL.Path = "/v1/responses"
			assert.Equal(t, tc.want, EnsureAutoGroupRouting(verify, "alias-auto-model").CurrentGroup())
		})
	}
}

func TestAutoGroupRoutingFailedTraceCannotRememberExplicitAffinity(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	for _, tc := range []struct {
		name, event, outcome string
		status               int
	}{
		{"failed event", `{"type":"response.failed"}`, "", http.StatusOK},
		{"incomplete event", `{"type":"response.incomplete"}`, "", http.StatusOK},
		{"cancelled event", `{"type":"response.cancelled"}`, "", http.StatusOK},
		{"error event", `{"type":"error"}`, "", http.StatusOK},
		{"failed outcome", `{"type":"response.completed"}`, "failed", http.StatusOK},
		{"upstream HTTP error", `{}`, "", http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"prompt_cache_key":%q}`, t.Name())
			seed := newAutoGroupRoutingTestContext(t, body, 213, 313)
			trace := relaytrace.New("auto-failed-affinity", "", "test", http.MethodPost, "/v1/chat/completions", "127.0.0.1", nil)
			seed.Request = seed.Request.WithContext(relaytrace.WithContext(seed.Request.Context(), trace))
			attempt := trace.BeginAttempt(0, http.MethodPost, "https://example.test/v1/responses", "http")
			attempt.ReceiveResponse(&http.Response{StatusCode: tc.status})
			attempt.ObserveSSE(tc.event)
			attempt.SetStreamResult("eof", tc.outcome, 1)
			routing := EnsureAutoGroupRouting(seed, "failed-affinity-model")
			routing.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
			routing.RememberSuccess(seed, &relaycommon.RelayInfo{UsingGroup: "default"})
			verify := newAutoGroupRoutingTestContext(t, body, 213, 313)
			assert.Equal(t, "vip", EnsureAutoGroupRouting(verify, "failed-affinity-model").CurrentGroup())
		})
	}
}

func TestAutoGroupRoutingSelectionPreservesFinalFailureStatus(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	c := newAutoGroupRoutingTestContext(t, `{}`, 214, 314)
	routing := EnsureAutoGroupRouting(c, "final-failure-model")
	for !routing.Exhausted() {
		routing.Advance(types.NewOpenAIError(errors.New("provider quota exceeded"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests))
	}
	_, _, err := SelectChannelForRequest(c, "final-failure-model", &RetryParam{Ctx: c, TokenGroup: "auto", ModelName: "final-failure-model"})
	require.NotNil(t, err)
	assert.Equal(t, http.StatusTooManyRequests, err.StatusCode)
	assert.Contains(t, err.Message, "provider quota exceeded")
}

func TestAutoGroupRoutingHistoriesWithSharedInstructionsStayIndependent(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const modelName = "shared-instructions-model"
	const prefix = `{"messages":[{"role":"system","content":"shared system"},{"role":"developer","content":"shared rules"},`
	first := newAutoGroupRoutingTestContext(t, prefix+`{"role":"user","content":"conversation A"}]}`, 215, 315)
	firstRouting := EnsureAutoGroupRouting(first, modelName)
	require.NotNil(t, firstRouting)
	firstRouting.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
	firstRouting.RememberSuccess(first, &relaycommon.RelayInfo{UsingGroup: "default"})
	second := newAutoGroupRoutingTestContext(t, prefix+`{"role":"user","content":"conversation B"}]}`, 215, 315)
	secondRouting := EnsureAutoGroupRouting(second, modelName)
	require.NotNil(t, secondRouting)
	assert.Equal(t, "vip", secondRouting.CurrentGroup())
	secondRouting.RememberSuccess(second, &relaycommon.RelayInfo{UsingGroup: "vip"})
	for _, test := range []struct{ name, group string }{{"A", "default"}, {"B", "vip"}} {
		t.Run(test.name, func(t *testing.T) {
			body := prefix + fmt.Sprintf(`{"role":"user","content":"conversation %s"},{"role":"assistant","content":"answer"},{"role":"user","content":"next"}]}`, test.name)
			continuation := newAutoGroupRoutingTestContext(t, body, 215, 315)
			assert.Equal(t, test.group, EnsureAutoGroupRouting(continuation, modelName).CurrentGroup())
		})
	}
}

func TestAutoGroupRoutingRevokedGroupDoesNotConsumeUsableLimit(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const modelName = "revoked-group-limit-model"
	createChannelSelectAutoGroupsChannel(t, db, 2261, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2262, "default", modelName)
	model.InitChannelCache()
	c := newAutoGroupRoutingTestContext(t, `{}`, 216, 316)
	common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"revoked", "vip", "default"})
	routing := EnsureAutoGroupRouting(c, modelName)
	require.NotNil(t, routing)
	for _, expected := range []string{"vip", "default", "vip", "default"} {
		channel, group, err := routing.SelectNextAvailableChannel(c, modelName, nil)
		require.NoError(t, err)
		require.NotNil(t, channel)
		assert.Equal(t, expected, group)
		routing.Advance(types.NewError(errors.New("provider failed"), types.ErrorCodeBadResponse))
	}
	assert.True(t, routing.Exhausted())
}

func TestAutoGroupRoutingRejectsUnsupportedEndpointsBeforeSelectingChannel(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const modelName = "unsupported-endpoint-model"
	createChannelSelectAutoGroupsChannel(t, db, 2271, "vip", modelName)
	model.InitChannelCache()
	for _, test := range []struct{ name, method, path, upgrade string }{
		{"Midjourney", http.MethodPost, "/mj/submit/imagine", ""},
		{"Suno", http.MethodPost, "/suno/submit/music", ""},
		{"video task", http.MethodPost, "/v1/videos", ""},
		{"Gemini durable prediction", http.MethodPost, "/v1beta/models/veo:predictLongRunning", ""},
		{"Gemini batch task", http.MethodPost, "/v1beta/models/gemini:batchGenerateContent", ""},
		{"Realtime", http.MethodGet, "/v1/realtime", "websocket"},
		{"Responses socket", http.MethodGet, "/v1/responses", "websocket"},
		{"WebSocket upgrade on HTTP route", http.MethodPost, "/v1/chat/completions", "websocket"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := newAutoGroupRoutingTestContext(t, `{}`, 217, 317)
			c.Request.Method, c.Request.URL.Path = test.method, test.path
			c.Request.Header.Set("Upgrade", test.upgrade)
			channel, _, selectErr := SelectChannelForRequest(c, modelName, &RetryParam{Ctx: c, TokenGroup: "auto", ModelName: modelName})
			require.NotNil(t, selectErr)
			assert.Nil(t, channel)
			assert.Equal(t, http.StatusBadRequest, selectErr.StatusCode)
			assert.Equal(t, types.ErrorCode("auto_group_unsupported_endpoint"), selectErr.Code)
			assert.Contains(t, selectErr.Message, "fixed-group key")
			assert.Contains(t, selectErr.Message, "固定分组令牌")
		})
	}
}

func TestAutoGroupRoutingRequiredTerminalControlsRememberedSuccess(t *testing.T) {
	setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	for _, test := range []struct {
		name, group string
		completed   bool
	}{{"missing terminal", "vip", false}, {"completed terminal", "default", true}} {
		t.Run(test.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"prompt_cache_key":%q}`, t.Name())
			seed := newAutoGroupRoutingTestContext(t, body, 218, 318)
			routing := EnsureAutoGroupRouting(seed, "required-terminal-model")
			require.NotNil(t, routing)
			routing.Advance(types.NewError(errors.New("first failed"), types.ErrorCodeBadResponse))
			stream := relaycommon.NewStreamStatus()
			stream.RequireTerminal()
			stream.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
			if test.completed {
				stream.MarkCompleted()
			}
			routing.RememberSuccess(seed, &relaycommon.RelayInfo{UsingGroup: "default", StreamStatus: stream})
			verify := newAutoGroupRoutingTestContext(t, body, 218, 318)
			assert.Equal(t, test.group, EnsureAutoGroupRouting(verify, "required-terminal-model").CurrentGroup())
		})
	}
}

func createChannelSelectAutoGroupsChannel(t *testing.T, db *gorm.DB, id int, group, modelName string) {
	t.Helper()
	priority := int64(0)
	weight := uint(100)
	require.NoError(t, db.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeOpenAI,
		Key:      fmt.Sprintf("key-%d", id),
		Status:   common.ChannelStatusEnabled,
		Name:     fmt.Sprintf("channel-%d", id),
		Weight:   &weight,
		Models:   modelName,
		Group:    group,
		Priority: &priority,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestAutoGroupRoutingSupportsNativeClaudeMessages(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	disableAutoGroupRedisForTest(t)
	const modelName = "claude-auto-routing"
	createChannelSelectAutoGroupsChannel(t, db, 2281, "vip", modelName)
	model.InitChannelCache()
	c := newAutoGroupRoutingTestContext(t, `{"messages":[{"role":"user","content":"hello"}]}`, 218, 318)
	c.Request.URL.Path = "/v1/messages"
	c.Request.URL.RawQuery = "beta=true"
	channel, group, err := EnsureAutoGroupRouting(c, modelName).SelectNextAvailableChannel(c, modelName, nil)
	require.NoError(t, err)
	require.NotNil(t, channel)
	assert.Equal(t, "vip", group)
}

func TestCacheGetRandomSatisfiedChannelUsesTokenAutoGroupsWhenGlobalAutoIsEmpty(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "auto-groups-runtime-model"
	createChannelSelectAutoGroupsChannel(t, db, 2101, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2102, "default", modelName)
	model.InitChannelCache()

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)

	retry := 0
	param := &RetryParam{
		Ctx:         ctx,
		TokenGroup:  "auto",
		ModelName:   modelName,
		RequestPath: "/v1/chat/completions",
		Retry:       &retry,
	}

	first, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, 2101, first.Id)
	assert.Equal(t, "vip", selectedGroup)
	assert.Equal(t, "vip", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
	assert.Empty(t, setting.GetAutoGroups(), "the selection must not depend on the global Auto list")

	param.IncreaseRetry()
	second, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.Equal(t, 2102, second.Id)
	assert.Equal(t, "default", selectedGroup)
	assert.Equal(t, "default", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
}
