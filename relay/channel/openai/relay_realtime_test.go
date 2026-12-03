package openai

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRealtimeAggregateCacheRateRequiresEveryInputReport(t *testing.T) {
	known := &dto.RealtimeUsage{InputTokens: 100, InputTokenDetails: dto.InputTokenDetails{CachedTokens: 20, CachedTokensPresent: true}}
	unknown := &dto.RealtimeUsage{InputTokens: 100}

	aggregate := &dto.RealtimeUsage{}
	mergeRealtimeUsage(aggregate, known)
	mergeRealtimeUsage(aggregate, unknown)
	assert.False(t, aggregate.InputTokenDetails.CachedTokensPresent, "missing cache details from one response keep the connection rate unknown")
	assert.Equal(t, 20, aggregate.InputTokenDetails.CachedTokens, "cache token totals remain available for billing and diagnostics")
	assert.Equal(t, 200, aggregate.InputTokens)

	allKnown := &dto.RealtimeUsage{}
	mergeRealtimeUsage(allKnown, known)
	mergeRealtimeUsage(allKnown, &dto.RealtimeUsage{InputTokens: 100, InputTokenDetails: dto.InputTokenDetails{CachedTokensPresent: true}})
	assert.True(t, allKnown.InputTokenDetails.CachedTokensPresent)
	assert.Equal(t, 20, allKnown.InputTokenDetails.CachedTokens)
	assert.Equal(t, 200, allKnown.InputTokens)
}

func TestChargeGuardRealtimeCountsFinalChargePerWebSocketConnection(t *testing.T) {
	oldDB, oldLogDB, oldRedis, oldBatch := model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled
	oldRatios := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled = oldDB, oldLogDB, oldRedis, oldBatch
		_ = ratio_setting.UpdateModelRatioByJSONString(oldRatios)
	})
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled = db, db, false, false
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{}, &model.Channel{}))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"charge-guard-realtime":1}`))
	const initialQuota, eachCharge = 100000000, 800000
	require.NoError(t, db.Create(&model.User{Id: 8901, Username: "realtime-charge-guard", Quota: initialQuota, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 8901, UserId: 8901, Key: "realtime-charge-guard", Status: common.TokenStatusEnabled, RemainQuota: initialQuota}).Error)

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, upgradeErr := upgrader.Upgrade(w, r, nil)
		if upgradeErr != nil {
			return
		}
		defer conn.Close()
		for index := range 5 {
			event := fmt.Sprintf(`{"type":"response.done","response":{"id":"response-%d","status":"completed","usage":{"total_tokens":800000,"input_tokens":800000,"output_tokens":0,"input_token_details":{"text_tokens":800000}}}}`, index)
			if writeErr := conn.WriteMessage(websocket.TextMessage, []byte(event)); writeErr != nil {
				return
			}
		}
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "completed"), time.Now().Add(time.Second))
	}))
	defer upstream.Close()

	finished := make(chan error, 1)
	var sequence atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, upgradeErr := upgrader.Upgrade(w, r, nil)
		if upgradeErr != nil {
			finished <- upgradeErr
			return
		}
		defer client.Close()
		target, _, dialErr := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(upstream.URL, "http"), nil)
		if dialErr != nil {
			finished <- dialErr
			return
		}
		defer target.Close()
		c, _ := gin.CreateTestContext(w)
		c.Request = r
		c.Set("token_charge_guard_epoch", int64(0))
		info := &relaycommon.RelayInfo{ClientWs: client, TargetWs: target, TokenId: 8901, UserId: 8901,
			TokenKey: "realtime-charge-guard", OriginModelName: "charge-guard-realtime", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "charge-guard-realtime"},
			UsingGroup: "default", UserGroup: "default", RequestId: fmt.Sprintf("realtime-live-session-%d", sequence.Add(1)), RelayFormat: types.RelayFormatOpenAIRealtime, StartTime: time.Now()}
		info.UserSetting.BillingPreference = "wallet_only"
		info.PriceData = hosttypes.PriceData{ModelRatio: 1, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
		if preErr := service.PreConsumeBilling(c, 100, info); preErr != nil {
			finished <- fmt.Errorf("preconsume: %v", preErr)
			return
		}
		apiErr, usage := OpenaiRealtimeHandler(c, info)
		if apiErr != nil {
			finished <- fmt.Errorf("unexpected adaptor error: %v", apiErr)
			return
		}
		// Exercise WssHelper's real aggregate finalizer and billing session.
		service.PostWssConsumeQuota(c, info, info.UpstreamModelName, usage, nil)
		if guardErr := service.TokenChargeGuardError(c); guardErr != nil {
			helper.WssError(c, client, guardErr.ToOpenAIError())
		} else {
			_ = client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "completed"), time.Now().Add(time.Second))
		}
		finished <- nil
	}))
	defer gateway.Close()
	for connection := range 5 {
		client, _, dialErr := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http"), nil)
		require.NoError(t, dialErr)
		require.NoError(t, client.SetReadDeadline(time.Now().Add(10*time.Second)))
		for range 5 {
			_, data, readErr := client.ReadMessage()
			require.NoError(t, readErr)
			assert.Contains(t, string(data), `"type":"response.done"`)
		}
		_, data, readErr := client.ReadMessage()
		if connection == 4 {
			require.NoError(t, readErr)
			assert.Contains(t, string(data), "abnormal_charge_detected")
			assert.NotContains(t, string(data), `"type":"response.done"`)
		} else {
			require.True(t, websocket.IsCloseError(readErr, websocket.CloseNormalClosure), "%v", readErr)
		}
		_ = client.Close()
		require.NoError(t, <-finished)
		guard, readErr := model.GetTokenChargeGuard(8901)
		require.NoError(t, readErr)
		assert.Equal(t, connection == 4, guard.Tripped, "only completed connections advance the window")
	}
	var token model.Token
	require.NoError(t, db.First(&token, 8901).Error)
	assert.True(t, token.ChargeGuardTripped)
	assert.Equal(t, common.TokenStatusDisabled, token.Status)
	// Existing Realtime billing charges each response and then the aggregate.
	// Monitoring observes that exact amount; it never adds its own deduction.
	assert.Equal(t, initialQuota-5*5*eachCharge*2, token.RemainQuota)
	assert.Equal(t, 5*5*eachCharge*2, token.UsedQuota)
	var events []map[string]any
	require.NoError(t, common.UnmarshalJsonStr(token.ChargeGuardState, &events))
	assert.Len(t, events, 5)
	for _, event := range events {
		assert.EqualValues(t, 5*eachCharge*2, event["quota"])
	}
}
