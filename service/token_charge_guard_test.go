package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestChargeGuardSpoolsCumulativeSmallWritesAndCleansPrivateFile(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
	c.Set("token_charge_guard_epoch", int64(0))
	finish := BeginTokenChargeGuardResponse(c)
	c.Header("Content-Type", "application/octet-stream")
	chunk := strings.Repeat("a", 32<<10)
	for range 65 {
		_, err := c.Writer.WriteString(chunk)
		require.NoError(t, err)
	}
	assert.Empty(t, recorder.Body.String())
	files, err := os.ReadDir(common.GetDiskCacheDir())
	require.NoError(t, err)
	require.Len(t, files, 1, "cumulative size must spill even when each write is below the threshold")
	info, err := files[0].Info()
	require.NoError(t, err)
	stored, err := os.ReadFile(filepath.Join(common.GetDiskCacheDir(), files[0].Name()))
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat(chunk, 65), string(stored))
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
	}
	finish()
	assert.Equal(t, strings.Repeat(chunk, 65), recorder.Body.String())
	files, err = os.ReadDir(common.GetDiskCacheDir())
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestChargeGuardSpoolsIncompleteLargeSSEBeforeInspectingTerminalMetadata(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			c.Set("token_charge_guard_epoch", int64(0))
			finish := BeginTokenChargeGuardResponse(c)
			c.Header("Content-Type", "text/event-stream")
			expected := sha256.New()
			prefix := "data: {\"b64_json\":\""
			_, err := c.Writer.WriteString(prefix)
			require.NoError(t, err)
			_, _ = expected.Write([]byte(prefix))
			chunk := strings.Repeat("a", 32<<10)
			for range 193 {
				_, err = c.Writer.WriteString(chunk)
				require.NoError(t, err)
				_, _ = expected.Write([]byte(chunk))
			}
			files, err := os.ReadDir(common.GetDiskCacheDir())
			require.NoError(t, err)
			require.Len(t, files, 1, "an unterminated large data line must spill before its newline arrives")
			assert.Empty(t, recorder.Body.String())
			kind := "image_generation.partial_image"
			if terminal {
				kind = "image_generation.completed"
			}
			suffix := "\",\"type\":\"" + kind + "\"}\r\n\r\n"
			_, err = c.Writer.WriteString(suffix)
			require.NoError(t, err)
			_, _ = expected.Write([]byte(suffix))
			assert.Equal(t, terminal, recorder.Body.Len() == 0, "business frames forward while terminal frames await settlement")
			finish()
			actual := sha256.Sum256(recorder.Body.Bytes())
			assert.Equal(t, expected.Sum(nil), actual[:], "large base64 payload remains byte exact")
			files, err = os.ReadDir(common.GetDiskCacheDir())
			require.NoError(t, err)
			assert.Empty(t, files)
		})
	}
}

func TestChargeGuardSpoolCleansFilesOnCancellationAndPanic(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	for _, panicking := range []bool{false, true} {
		t.Run(fmt.Sprint(panicking), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			requestContext, cancel := context.WithCancel(t.Context())
			defer cancel()
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestContext)
			c.Set("token_charge_guard_epoch", int64(0))
			operation := func() {
				finish := BeginTokenChargeGuardResponse(c)
				defer finish()
				_, err := c.Writer.WriteString(strings.Repeat("private response", 100000))
				require.NoError(t, err)
				if panicking {
					panic("handler panic")
				}
				cancel()
			}
			if panicking {
				assert.Panics(t, operation)
			} else {
				operation()
			}
			assert.Empty(t, recorder.Body.String(), "a failed request must not replay its buffered success body")
			files, err := filepath.Glob(filepath.Join(common.GetDiskCacheDir(), "*.tmp"))
			require.NoError(t, err)
			assert.Empty(t, files)
		})
	}
}

func TestChargeGuardSpoolFailureReturnsAnErrorWithoutLeakingBufferedData(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(blocked, []byte("blocked"), 0600))
	common.SetDiskCacheConfig(common.DiskCacheConfig{Path: blocked})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set("token_charge_guard_epoch", int64(0))
	finish := BeginTokenChargeGuardResponse(c)
	_, err := c.Writer.WriteString(strings.Repeat("private response", 100000))
	require.Error(t, err)
	finish()
	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "charge_monitor_unavailable")
	assert.NotContains(t, recorder.Body.String(), "private response")
}

func TestChargeGuardRejectsMalformedOrOversizedStreamMetadataWithoutReadingWholeImage(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	for _, suffix := range []string{
		"\",\"type\":\"" + strings.Repeat("x", 1024) + "\"}\n\n",
		"\",\"type\":{\"nested\":true}}\n\n",
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		c.Set("token_charge_guard_epoch", int64(0))
		finish := BeginTokenChargeGuardResponse(c)
		c.Header("Content-Type", "text/event-stream")
		_, err := c.Writer.WriteString("data: {\"b64_json\":\"" + strings.Repeat("a", 2<<20))
		require.NoError(t, err)
		_, err = c.Writer.WriteString(suffix)
		require.Error(t, err)
		finish()
		assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
		assert.NotContains(t, recorder.Body.String(), "b64_json")
		files, err := os.ReadDir(common.GetDiskCacheDir())
		require.NoError(t, err)
		assert.Empty(t, files)
	}
}

func TestChargeGuardResponseReplacesTriggeringJSONAndPreservesNormalReply(t *testing.T) {
	for _, tripped := range []bool{false, true} {
		t.Run(fmt.Sprint(tripped), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Set("token_charge_guard_epoch", int64(0))
			finish := BeginTokenChargeGuardResponse(c)
			c.Header("Content-Type", "application/json")
			c.Header("Content-Length", "22")
			c.Header("Content-Encoding", "identity")
			_, err := c.Writer.WriteString(`{"answer":"completed"}`)
			require.NoError(t, err)
			assert.Empty(t, recorder.Body.String(), "billing must finish before a non-stream reply is committed")
			if tripped {
				c.Set("token_charge_guard_error", newTokenChargeGuardError())
			}
			finish()
			if tripped {
				assert.Equal(t, http.StatusForbidden, recorder.Code)
				assert.Contains(t, recorder.Body.String(), "abnormal_charge_detected")
				assert.Contains(t, recorder.Body.String(), "异常扣费监测")
				assert.NotContains(t, recorder.Body.String(), "completed")
				assert.Empty(t, recorder.Header().Get("Content-Length"))
				assert.Empty(t, recorder.Header().Get("Content-Encoding"))
			} else {
				assert.Equal(t, `{"answer":"completed"}`, recorder.Body.String())
				assert.Equal(t, "22", recorder.Header().Get("Content-Length"))
			}
		})
	}
}

func TestChargeGuardStreamDeliversDeltasButWithholdsSuccessUntilSettlement(t *testing.T) {
	for _, tc := range []struct {
		path, terminal string
	}{
		{"/v1/chat/completions", "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\r\n\r\n"},
		{"/v1/messages", "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"},
		{"/v1/responses", "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"},
		{"/v1beta/models/test:streamGenerateContent", "data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
			c.Set("token_charge_guard_epoch", int64(0))
			finish := BeginTokenChargeGuardResponse(c)
			c.Header("Content-Type", "text/event-stream")
			_, err := c.Writer.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
			require.NoError(t, err)
			c.Writer.Flush()
			assert.Contains(t, recorder.Body.String(), "hello", "business deltas remain streaming")
			for _, part := range []string{tc.terminal[:len(tc.terminal)/2], tc.terminal[len(tc.terminal)/2:], "data: [DO", "NE]\n\n"} {
				_, err = c.Writer.WriteString(part)
				require.NoError(t, err)
			}
			assert.NotContains(t, recorder.Body.String(), "finish_reason")
			assert.NotContains(t, recorder.Body.String(), "message_stop")
			assert.NotContains(t, recorder.Body.String(), "response.completed")
			assert.NotContains(t, recorder.Body.String(), "finishReason")
			assert.NotContains(t, recorder.Body.String(), "[DONE]")
			c.Set("token_charge_guard_error", newTokenChargeGuardError())
			finish()
			body := recorder.Body.String()
			assert.Contains(t, body, "异常扣费监测")
			assert.NotContains(t, body, "finish_reason")
			if tc.path == "/v1/messages" || tc.path == "/v1/responses" {
				assert.Contains(t, body, "event: error")
				assert.NotContains(t, body, "[DONE]")
			} else {
				assert.Less(t, strings.Index(body, "abnormal_charge_detected"), strings.Index(body, "[DONE]"), "the error precedes termination")
			}
		})
	}
}

func TestChargeGuardStreamPreservesSuccessfulAndLargeImageEvents(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	c.Set("token_charge_guard_epoch", int64(0))
	finish := BeginTokenChargeGuardResponse(c)
	c.Header("Content-Type", "text/event-stream")
	image := "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"" + strings.Repeat("a", 2<<20) + "\"}\n\n"
	_, err := c.Writer.WriteString(image)
	require.NoError(t, err)
	assert.Empty(t, recorder.Body.String(), "a completed image is a final deliverable, not an incremental preview")
	_, err = c.Writer.WriteString("data: [DONE]\n\n")
	require.NoError(t, err)
	finish()
	assert.Equal(t, image+"data: [DONE]\n\n", recorder.Body.String())
}

func TestChargeGuardResponseDoesNotBufferDisabledKeysOrModelListing(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(method, "/v1/models", nil)
		c.Set("token_charge_guard_epoch", int64(0))
		c.Set("token_charge_guard_disabled", true)
		finish := BeginTokenChargeGuardResponse(c)
		_, err := c.Writer.WriteString("unchanged")
		require.NoError(t, err)
		assert.Equal(t, "unchanged", recorder.Body.String())
		finish()
	}
}

func TestChargeGuardRecordsSettledAbsoluteAmountWithoutChangingBilling(t *testing.T) {
	truncate(t)
	seedUser(t, 9301, 10000000)
	seedToken(t, 9301, 9301, "charge-guard-settlement", 10000000)
	info := &relaycommon.RelayInfo{TokenId: 9301, TokenKey: "charge-guard-settlement", UserId: 9301}
	for index := range 5 {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Set("token_charge_guard_epoch", int64(0))
		info.RequestId = fmt.Sprintf("request-%d", index)
		require.NoError(t, SettleBilling(c, info, 800000))
		assert.Equal(t, index == 4, TokenChargeGuardError(c) != nil)
	}
	token, err := model.GetTokenById(9301)
	require.NoError(t, err)
	assert.True(t, token.ChargeGuardTripped)
	assert.Equal(t, common.TokenStatusDisabled, token.Status)
	assert.Equal(t, 4000000, token.UsedQuota)
	assert.Equal(t, 6000000, token.RemainQuota)
}

func TestChargeGuardCompletedZeroChargeFailuresMoveTheWindow(t *testing.T) {
	for _, attempted := range []bool{false, true} {
		t.Run(fmt.Sprintf("attempted_%t", attempted), func(t *testing.T) {
			truncate(t)
			seedUser(t, 9401, 10000000)
			seedToken(t, 9401, 9401, "charge-zero-window", 10000000)
			for index := range 4 {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Set("token_charge_guard_epoch", int64(0))
				info := &relaycommon.RelayInfo{TokenId: 9401, UserId: 9401, RequestId: fmt.Sprintf("expensive-%d", index)}
				require.Nil(t, RecordTokenChargeGuard(c, info, 800000))
			}
			for index := range 10 {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Set("token_charge_guard_epoch", int64(0))
				c.Set("token_charge_guard_upstream_attempted", attempted)
				info := &relaycommon.RelayInfo{TokenId: 9401, UserId: 9401, RequestId: fmt.Sprintf("failed-%d", index)}
				FinalizeUnsettledTokenChargeGuard(c, info)
				FinalizeUnsettledTokenChargeGuard(c, info)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set("token_charge_guard_epoch", int64(0))
			apiErr := RecordTokenChargeGuard(c, &relaycommon.RelayInfo{TokenId: 9401, UserId: 9401, RequestId: "last-high"}, 800000)
			assert.Equal(t, !attempted, apiErr != nil, "genuine completed zero-cost failures evict old expensive requests; malformed requests do not")
		})
	}
}

func TestChargeGuardObservesFundingCommittedDespiteTokenAdjustmentError(t *testing.T) {
	truncate(t)
	seedUser(t, 9402, 10000000)
	seedToken(t, 9402, 9402, "charge-partial-settle", 10000000)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 9402).Updates(map[string]any{"charge_guard_window": 1, "charge_guard_max": 0, "charge_guard_threshold": 100}).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set("token_charge_guard_epoch", int64(0))
	info := &relaycommon.RelayInfo{TokenId: 9402, TokenKey: "charge-partial-settle", UserId: 9402, UserQuota: 10000000, RequestId: "partial-commit"}
	session := &BillingSession{relayInfo: info, funding: &WalletFunding{userId: 9402}}
	require.Nil(t, session.preConsume(c, 10))
	info.Billing = session
	failure := errors.New("test token adjustment rejected")
	callback := "test_charge_guard_token_adjustment"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" {
			if values, ok := tx.Statement.Dest.(map[string]any); ok {
				if _, present := values["remain_quota"]; present {
					tx.AddError(failure)
				}
			}
		}
	}))
	t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Update().Remove(callback)) })
	err := SettleBilling(c, info, 200)
	assert.ErrorIs(t, err, failure, "the original billing failure remains authoritative")
	amount, committed := session.CommittedCharge()
	assert.True(t, committed)
	assert.Equal(t, 200, amount)
	token, err := model.GetTokenById(9402)
	require.NoError(t, err)
	assert.True(t, token.ChargeGuardTripped, "funding already committed the actual charge")
	assert.Equal(t, 10, token.UsedQuota, "monitoring does not retry the failed token adjustment")
	var user model.User
	require.NoError(t, model.DB.First(&user, 9402).Error)
	assert.Equal(t, 9999800, user.Quota)
	session.Refund(c)
	require.NoError(t, model.DB.First(&user, 9402).Error)
	assert.Equal(t, 9999800, user.Quota, "settled funding is not refunded")
}

func TestChargeGuardRefundRecordsOnlyConfirmedFundingOutcome(t *testing.T) {
	for _, refundFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("refund_failure_%t", refundFails), func(t *testing.T) {
			truncate(t)
			seedUser(t, 9403, 10000000)
			seedToken(t, 9403, 9403, "charge-refund-outcome", 10000000)
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 9403).Updates(map[string]any{"charge_guard_window": 1, "charge_guard_max": 0, "charge_guard_threshold": 100}).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Set("token_charge_guard_epoch", int64(0))
			c.Set("token_charge_guard_upstream_attempted", true)
			info := &relaycommon.RelayInfo{TokenId: 9403, TokenKey: "charge-refund-outcome", UserId: 9403, UserQuota: 10000000, RequestId: "refunded-failure"}
			session := &BillingSession{relayInfo: info, funding: &WalletFunding{userId: 9403}}
			require.Nil(t, session.preConsume(c, 200))
			info.Billing = session
			if refundFails {
				callback := "test_charge_guard_refund_failure"
				require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == "users" {
						tx.AddError(errors.New("test funding refund rejected"))
					}
				}))
				t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Update().Remove(callback)) })
			}
			session.Refund(c)
			FinalizeUnsettledTokenChargeGuard(c, info)
			require.Eventually(t, func() bool { _, ready := session.CommittedCharge(); return ready }, time.Second, time.Millisecond)
			amount, ready := session.CommittedCharge()
			require.True(t, ready)
			want := 0
			if refundFails {
				want = 200
			}
			assert.Equal(t, want, amount)
			token, err := model.GetTokenById(9403)
			require.NoError(t, err)
			assert.Equal(t, refundFails, token.ChargeGuardTripped)
			var user model.User
			require.NoError(t, model.DB.First(&user, 9403).Error)
			assert.Equal(t, 10000000-want, user.Quota)
		})
	}
}

func TestChargeGuardCombinesConfirmedRefundAndViolationFeeOnce(t *testing.T) {
	truncate(t)
	seedUser(t, 9404, 10000000)
	seedToken(t, 9404, 9404, "charge-refund-plus-fee", 10000000)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 9404).Updates(map[string]any{"charge_guard_window": 1, "charge_guard_max": 0, "charge_guard_threshold": 100}).Error)
	settings := model_setting.GetGrokSettings()
	before := *settings
	settings.ViolationDeductionEnabled, settings.ViolationDeductionAmount = true, 0.0004
	t.Cleanup(func() { *settings = before })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set("token_charge_guard_epoch", int64(0))
	c.Set("token_charge_guard_upstream_attempted", true)
	info := &relaycommon.RelayInfo{TokenId: 9404, TokenKey: "charge-refund-plus-fee", UserId: 9404, UserQuota: 10000000, RequestId: "refund-with-fee", StartTime: time.Now()}
	info.ChannelMeta = &relaycommon.ChannelMeta{}
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	session := &BillingSession{relayInfo: info, funding: &WalletFunding{userId: 9404}}
	require.Nil(t, session.preConsume(c, 500))
	info.Billing = session
	finish := BeginTokenChargeGuardFailureFinalization(c)
	session.Refund(c)
	apiErr := types.NewErrorWithStatusCode(errors.New(CSAMViolationMarker), types.ErrorCodeViolationFeeGrokCSAM, http.StatusForbidden)
	require.True(t, ChargeViolationFeeIfNeeded(c, info, apiErr))
	finish()
	FinalizeUnsettledTokenChargeGuard(c, info)
	require.NotNil(t, TokenChargeGuardError(c), "the latest error reflects the fee-triggered guard after the refund")
	token, err := model.GetTokenById(9404)
	require.NoError(t, err)
	assert.True(t, token.ChargeGuardTripped)
	assert.Equal(t, 200, token.UsedQuota, "refund normal reserve and bill only the existing violation fee")
	var user model.User
	require.NoError(t, model.DB.First(&user, 9404).Error)
	assert.Equal(t, 9999800, user.Quota)
	var events []struct {
		Quota int `json:"quota"`
	}
	require.NoError(t, common.UnmarshalJsonStr(token.ChargeGuardState, &events))
	require.Len(t, events, 1)
	assert.Equal(t, 200, events[0].Quota, "one logical request counts its final total once")
}

func TestChargeGuardRefundFinalizerDoesNotReinsertAnEvictedRequest(t *testing.T) {
	truncate(t)
	seedUser(t, 9405, 10000000)
	seedToken(t, 9405, 9405, "charge-refund-eviction", 10000000)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 9405).Updates(map[string]any{"charge_guard_window": 1, "charge_guard_max": 0, "charge_guard_threshold": 100}).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set("token_charge_guard_epoch", int64(0))
	c.Set("token_charge_guard_upstream_attempted", true)
	info := &relaycommon.RelayInfo{TokenId: 9405, TokenKey: "charge-refund-eviction", UserId: 9405, UserQuota: 10000000, RequestId: "older-refund"}
	session := &BillingSession{relayInfo: info, funding: &WalletFunding{userId: 9405}}
	require.Nil(t, session.preConsume(c, 200))
	info.Billing = session
	session.Refund(c)
	require.Eventually(t, func() bool { _, ready := session.CommittedCharge(); return ready }, time.Second, time.Millisecond)
	tripped, err := model.RecordTokenCharge(9405, 0, "newer-completion", 50)
	require.NoError(t, err)
	require.False(t, tripped)
	before, err := model.GetTokenById(9405)
	require.NoError(t, err)
	FinalizeUnsettledTokenChargeGuard(c, info)
	after, err := model.GetTokenById(9405)
	require.NoError(t, err)
	assert.Equal(t, before.ChargeGuardState, after.ChargeGuardState, "a delayed response finalizer must not insert an already finalized refund again")
}

func TestChargeGuardRealtimeObservesFundingDespiteTokenAdjustmentError(t *testing.T) {
	truncate(t)
	seedUser(t, 9406, 10000000)
	seedToken(t, 9406, 9406, "charge-realtime-partial", 10000000)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 9406).Updates(map[string]any{"charge_guard_window": 1, "charge_guard_max": 0, "charge_guard_threshold": 100}).Error)
	oldRatios := ratio_setting.ModelRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"charge-realtime-partial":1}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios)) })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("token_charge_guard_epoch", int64(0))
	info := &relaycommon.RelayInfo{TokenId: 9406, TokenKey: "charge-realtime-partial", UserId: 9406, OriginModelName: "charge-realtime-partial", UsingGroup: "default", UserGroup: "default", RequestId: "partial-realtime", ChannelMeta: &relaycommon.ChannelMeta{}}
	failure := errors.New("test realtime token adjustment rejected")
	const callback = "test_charge_guard_realtime_token_adjustment"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" {
			if values, ok := tx.Statement.Dest.(map[string]any); ok {
				if _, present := values["remain_quota"]; present {
					tx.AddError(failure)
				}
			}
		}
	}))
	t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Update().Remove(callback)) })
	usage := &dto.RealtimeUsage{TotalTokens: 200, InputTokens: 200}
	usage.InputTokenDetails.TextTokens = 200
	charged, err := PreWssConsumeQuota(c, info, usage)
	assert.ErrorIs(t, err, failure)
	assert.Equal(t, 200, charged, "a committed funding charge cannot be retried as unbilled usage")
	require.Nil(t, TokenChargeGuardError(c), "incremental billing cannot finalize a connection request")
	assert.Equal(t, 200, c.GetInt("token_charge_guard_realtime_quota"))
	info.RelayFormat = types.RelayFormatOpenAIRealtime
	info.PriceData.ModelRatio, info.PriceData.GroupRatioInfo.GroupRatio = 1, 1
	PostWssConsumeQuota(c, info, info.OriginModelName, usage, nil)
	require.NotNil(t, TokenChargeGuardError(c))
	token, err := model.GetTokenById(9406)
	require.NoError(t, err)
	assert.True(t, token.ChargeGuardTripped)
	var user model.User
	require.NoError(t, model.DB.First(&user, 9406).Error)
	assert.Equal(t, 9999600, user.Quota, "both confirmed funding deductions are observed despite token update errors")
}
