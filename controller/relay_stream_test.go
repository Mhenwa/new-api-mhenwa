package controller

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayKeepAliveDuringImagePreparation(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previousEnabled, previousInterval := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	previousCount, previousMedia := constant.CountToken, constant.GetMediaToken
	fetchSettings := system_setting.GetFetchSetting()
	previousFetchSettings := *fetchSettings
	fetchSettings.AllowPrivateIp = true
	fetchSettings.AllowedPorts = []string{"1-65535"}
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = true, 1
	constant.CountToken, constant.GetMediaToken = true, true
	t.Cleanup(func() {
		settings.PingIntervalEnabled, settings.PingIntervalSeconds = previousEnabled, previousInterval
		constant.CountToken, constant.GetMediaToken = previousCount, previousMedia
		*fetchSettings = previousFetchSettings
	})
	service.InitHttpClient()

	imageRequested := make(chan struct{})
	releaseImage := make(chan struct{})
	var releaseOnce sync.Once
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(imageRequested)
		<-releaseImage
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer imageServer.Close()
	engine := gin.New()
	engine.POST("/v1/messages", func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-sonnet-4-20250514")
		Relay(c, types.RelayFormatClaude)
	})
	gateway := httptest.NewServer(engine)
	defer gateway.Close()
	defer releaseOnce.Do(func() { close(releaseImage) })

	body := `{"model":"claude-sonnet-4-20250514","max_tokens":16,"stream":true,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"` + imageServer.URL + `"}}]}]}`
	client := &http.Client{Timeout: 4 * time.Second}
	response, err := client.Post(gateway.URL+"/v1/messages", "application/json", strings.NewReader(body))
	require.NoError(t, err, "the gateway must send keepalive while its image download is blocked")
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, "text/event-stream", response.Header.Get("Content-Type"))
	reader := bufio.NewReader(response.Body)
	for range 2 {
		line, readErr := reader.ReadString('\n')
		require.NoError(t, readErr)
		require.Equal(t, ": PING\n", line)
		line, readErr = reader.ReadString('\n')
		require.NoError(t, readErr)
		require.Equal(t, "\n", line)
	}
	select {
	case <-imageRequested:
	default:
		t.Fatal("the request never reached image preparation")
	}
	releaseOnce.Do(func() { close(releaseImage) })
	remaining, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Contains(t, string(remaining), "event: error\n")
	require.Contains(t, string(remaining), `"type":"error"`)
	require.Contains(t, string(remaining), "data: ")
}

func TestAutoGroupAttemptBuffersControlEventsAndRetriesBeforeOutput(t *testing.T) {
	for _, tc := range []struct {
		name, first string
		fail        bool
	}{
		{"responses lifecycle", "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"old\"}}\n\n", false},
		{"chat role", "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n", false},
		{"empty tool calls", "data: {\"choices\":[{\"delta\":{\"tool_calls\":[]}}]}\n\n", false},
		{"empty content array", "data: {\"choices\":[{\"delta\":{\"content\":[]}}]}\n\n", false},
		{"empty message item", "data: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"message\",\"content\":[]}}\n\n", false},
		{"empty delta", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"\"}\n\n", false},
		{"upstream failure", "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"provider failed\"}}}\n\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			original := c.Request.Context()
			attempt := service.BeginAutoGroupAttempt(c, time.Second)
			c.Header("Content-Type", "text/event-stream")
			_, _ = io.WriteString(c.Writer, tc.first)
			c.Writer.Flush()
			assert.Empty(t, recorder.Body.String(), "control events from a discarded attempt must not reach the client")
			assert.False(t, attempt.Committed())
			if tc.fail {
				require.Error(t, attempt.ResponseError(nil))
			} else {
				_, err := io.WriteString(c.Writer, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
				require.NoError(t, err)
				assert.True(t, attempt.Committed())
				assert.Contains(t, recorder.Body.String(), "hello")
				assert.Contains(t, recorder.Body.String(), tc.first)
			}
			attempt.Finish()
			assert.Equal(t, original, c.Request.Context())
		})
	}
}

func TestAutoGroupAttemptTimeoutCancelsAndJoinsUpstream(t *testing.T) {
	service.InitHttpClient()
	started, stopped := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		close(stopped)
	}))
	defer upstream.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	attempt := service.BeginAutoGroupAttempt(c, 200*time.Millisecond)
	request, err := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader("{}"))
	require.NoError(t, err)
	_, err = channel.DoRequest(c, request, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}})
	require.Error(t, err)
	<-started
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("the previous upstream request was not cancelled")
	}
	apiErr := attempt.ResponseError(nil)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeChannelResponseTimeExceeded, apiErr.GetErrorCode())
	attempt.Finish()
	assert.NoError(t, c.Request.Context().Err())
}

type autoGroupRelayTest struct {
	engine *gin.Engine
	user   *model.User
	token  *model.Token
	mu     sync.Mutex
	order  []string
}

func newAutoGroupRelayTest(t *testing.T, upstream func(string, int, http.ResponseWriter, *http.Request)) *autoGroupRelayTest {
	t.Helper()
	user, token := setupResponsesWSRequestTest(t)
	configureTokenAutoGroupsTest(t, "5", `["vip","default"]`)
	require.NoError(t, i18n.Init())
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP","auto":"Auto"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":2}`))
	previousPrices := ratio_setting.ModelPrice2JSONString()
	previousBatch, previousLogs, previousCount, previousErrorLogs := common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, constant.ErrorLogEnabled
	previousStreamingTimeout := constant.StreamingTimeout
	common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, constant.ErrorLogEnabled = false, true, false, false
	constant.StreamingTimeout = 20
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"auto-routing-model":0.0001}`))
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
		common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, constant.ErrorLogEnabled = previousBatch, previousLogs, previousCount, previousErrorLogs
		constant.StreamingTimeout = previousStreamingTimeout
	})
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.Log{}))
	require.NoError(t, model.DB.Model(user).Updates(map[string]any{"quota": 10000, "setting": `{"billing_preference":"wallet_only"}`}).Error)
	token.Group, token.AutoGroups, token.CrossGroupRetry = "auto", `["vip","default"]`, true
	token.AutoGroupTimeoutSeconds, token.AutoGroupAffinitySeconds = 1, 300
	token.RemainQuota = 10000
	require.NoError(t, model.DB.Save(token).Error)
	fixture := &autoGroupRelayTest{user: user, token: token}
	for _, group := range []string{"vip", "default"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			fixture.mu.Lock()
			fixture.order = append(fixture.order, group)
			attempt := len(fixture.order)
			fixture.mu.Unlock()
			upstream(group, attempt, w, r)
		}))
		t.Cleanup(server.Close)
		ch := &model.Channel{Name: "auto-" + group, Key: "fixture-upstream-key", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI, Group: group, Models: "auto-routing-model", BaseURL: &server.URL}
		require.NoError(t, model.DB.Create(ch).Error)
		require.NoError(t, model.DB.Create(&model.Ability{ChannelId: ch.Id, Group: group, Model: "auto-routing-model", Enabled: true}).Error)
	}
	service.InitHttpClient()
	engine := gin.New()
	engine.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		defer common.CleanupBodyStorage(c)
		Relay(c, types.RelayFormatOpenAI)
	})
	fixture.engine = engine
	return fixture
}

func (f *autoGroupRelayTest) request(t *testing.T, cacheKey string, stream bool) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"model":"auto-routing-model","messages":[{"role":"user","content":"hello"}],"prompt_cache_key":%q,"stream":%t}`, cacheKey, stream)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, r)
	return w
}

func TestAutoGroupRelayTwoRoundsAndSingleSettlement(t *testing.T) {
	fixture := newAutoGroupRelayTest(t, func(group string, attempt int, w http.ResponseWriter, r *http.Request) {
		if attempt <= 3 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"upstream rejected","type":"upstream_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"auto-ok","choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})
	response := fixture.request(t, "first-chain", false)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "answer")
	assert.Equal(t, []string{"vip", "default", "vip", "default"}, fixture.order)
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&user, fixture.user.Id).Error)
	require.NoError(t, model.DB.First(&token, fixture.token.Id).Error)
	assert.Equal(t, 9950, user.Quota, "only the successful group is billed once")
	assert.Equal(t, 9950, token.RemainQuota)
	assert.Equal(t, 50, token.UsedQuota)
	var consumes int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("token_id = ? AND type = ?", token.Id, model.LogTypeConsume).Count(&consumes).Error)
	assert.EqualValues(t, 1, consumes)
	response = fixture.request(t, "first-chain", false)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, "default", fixture.order[4], "related requests reuse the last successful group")
	response = fixture.request(t, "independent-chain", false)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, "vip", fixture.order[5], "independent requests restart at the first group")
}

func TestRelayChargeGuardNewestResponseAndNextAuthentication(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream_%t", stream), func(t *testing.T) {
			fixture := newAutoGroupRelayTest(t, func(_ string, _ int, w http.ResponseWriter, r *http.Request) {
				if !stream {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"id":"guard-answer","choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"id\":\"guard-answer\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"answer\"},\"finish_reason\":null}]}\n\n")
				w.(http.Flusher).Flush()
				_, _ = io.WriteString(w, "data: {\"id\":\"guard-answer\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\ndata: [DONE]\n\n")
			})
			fixture.token.ChargeGuardWindow, fixture.token.ChargeGuardMax, fixture.token.ChargeGuardThreshold = 10, 4, 99
			require.NoError(t, fixture.token.Update())
			gateway := httptest.NewServer(fixture.engine)
			t.Cleanup(gateway.Close)
			client := gateway.Client()
			client.Timeout = 5 * time.Second
			request := func() (int, string) {
				body := fmt.Sprintf(`{"model":"auto-routing-model","messages":[{"role":"user","content":"hello"}],"stream":%t}`, stream)
				req, err := http.NewRequest(http.MethodPost, gateway.URL+"/v1/chat/completions", strings.NewReader(body))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
				response, err := client.Do(req)
				require.NoError(t, err)
				payload, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				require.NoError(t, response.Body.Close())
				return response.StatusCode, string(payload)
			}
			for range 4 {
				status, body := request()
				require.Equal(t, http.StatusOK, status, body)
				require.Contains(t, body, "answer")
				require.NotContains(t, body, "abnormal_charge_detected")
			}
			status, body := request()
			if stream {
				assert.Equal(t, http.StatusOK, status, "already-started SSE retains its HTTP status")
				errorAt, doneAt := strings.Index(body, "abnormal_charge_detected"), strings.Index(body, "[DONE]")
				assert.GreaterOrEqual(t, errorAt, 0, body)
				assert.Greater(t, doneAt, errorAt, "the error must precede the stream end marker")
				assert.NotContains(t, body, `"finish_reason":"stop"`, "do not publish a successful terminal frame after the guard trips")
			} else {
				assert.Equal(t, http.StatusForbidden, status, body)
				assert.NotContains(t, body, "guard-answer", "the non-stream result must be replaced by the monitoring error")
			}
			assert.Contains(t, body, "abnormal_charge_detected")
			assert.Contains(t, body, "异常扣费监测，已停用此key")
			status, body = request()
			assert.Equal(t, http.StatusForbidden, status, body)
			assert.Contains(t, body, "abnormal_charge_detected")
			fixture.mu.Lock()
			attempts := len(fixture.order)
			fixture.mu.Unlock()
			assert.Equal(t, 5, attempts, "neither the trigger nor the next rejection may retry upstream")
			var token model.Token
			var user model.User
			require.NoError(t, model.DB.First(&token, fixture.token.Id).Error)
			require.NoError(t, model.DB.First(&user, fixture.user.Id).Error)
			assert.True(t, token.ChargeGuardTripped)
			assert.Equal(t, common.TokenStatusDisabled, token.Status)
			assert.Equal(t, 9500, user.Quota, "the five actual successful upstream requests remain settled exactly once")
			assert.Equal(t, 9500, token.RemainQuota)
			assert.Equal(t, 500, token.UsedQuota)
			var consumes int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("token_id = ? AND type = ?", token.Id, model.LogTypeConsume).Count(&consumes).Error)
			assert.EqualValues(t, 5, consumes)
		})
	}
}

func TestRelayChargeGuardDisabledAllowsExpensiveRequests(t *testing.T) {
	fixture := newAutoGroupRelayTest(t, func(_ string, _ int, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})
	fixture.token.ChargeGuardDisabled = true
	fixture.token.ChargeGuardWindow, fixture.token.ChargeGuardMax, fixture.token.ChargeGuardThreshold = 10, 4, 99
	require.NoError(t, fixture.token.Update())
	for range 6 {
		response := fixture.request(t, "disabled-charge-monitor", false)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Contains(t, response.Body.String(), "answer")
	}
	token, err := model.GetTokenById(fixture.token.Id)
	require.NoError(t, err)
	assert.False(t, token.ChargeGuardTripped)
	assert.Equal(t, common.TokenStatusEnabled, token.Status)
	assert.Equal(t, 600, token.UsedQuota)
}

func TestRelayChargeGuardDoesNotDisableHealthyProviderChannels(t *testing.T) {
	fixture := newAutoGroupRelayTest(t, func(_ string, _ int, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})
	previousDisable, previousRanges := common.AutomaticDisableChannelEnabled, operation_setting.AutomaticDisableStatusCodeRanges
	common.AutomaticDisableChannelEnabled = true
	operation_setting.AutomaticDisableStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 403, End: 403}}
	t.Cleanup(func() {
		common.AutomaticDisableChannelEnabled, operation_setting.AutomaticDisableStatusCodeRanges = previousDisable, previousRanges
	})
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name IN ?", []string{"auto-vip", "auto-default"}).Update("auto_ban", 1).Error)
	fixture.token.ChargeGuardWindow, fixture.token.ChargeGuardMax, fixture.token.ChargeGuardThreshold = 10, 0, 99
	require.NoError(t, fixture.token.Update())
	response := fixture.request(t, "healthy-provider-monitor", false)
	assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "abnormal_charge_detected")
	var channels []model.Channel
	require.NoError(t, model.DB.Where("name IN ?", []string{"auto-vip", "auto-default"}).Find(&channels).Error)
	require.Len(t, channels, 2)
	for _, channel := range channels {
		assert.Equal(t, common.ChannelStatusEnabled, channel.Status, "local key protection must not punish the healthy upstream")
	}
	assert.Len(t, fixture.order, 1, "a charge guard rejection never retries another group")
}

func TestAutoGroupRelayExhaustionReportsLastGroupAndRefunds(t *testing.T) {
	fixture := newAutoGroupRelayTest(t, func(group string, attempt int, w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprintf(w, `{"error":{"message":%q,"type":"upstream_error"}}`, group+" quota exceeded")
	})
	response := fixture.request(t, "all-fail", false)
	assert.Equal(t, http.StatusTooManyRequests, response.Code, response.Body.String())
	assert.Equal(t, []string{"vip", "default", "vip", "default"}, fixture.order)
	assert.Contains(t, response.Body.String(), "default quota exceeded")
	assert.Contains(t, response.Body.String(), "All available groups failed")
	assert.Contains(t, response.Body.String(), "所有可用分组均失败")
	require.Eventually(t, func() bool {
		var user model.User
		var token model.Token
		return model.DB.First(&user, fixture.user.Id).Error == nil && model.DB.First(&token, fixture.token.Id).Error == nil && user.Quota == 10000 && token.RemainQuota == 10000 && token.UsedQuota == 0
	}, time.Second, 10*time.Millisecond, "the one request reservation must be refunded")
}

func TestAutoGroupImageRelaySwitchesAndBillsOnlySuccessfulGroup(t *testing.T) {
	fixture := newAutoGroupRelayTest(t, func(group string, attempt int, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if group == "vip" {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"message":"image provider unavailable","type":"upstream_error"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"created":1,"data":[{"b64_json":"aW1hZ2U="}]}`)
	})
	fixture.engine.POST("/v1/images/generations", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		defer common.CleanupBodyStorage(c)
		Relay(c, types.RelayFormatOpenAIImage)
	})
	r := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"auto-routing-model","prompt":"red square","n":1,"response_format":"b64_json"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	w := httptest.NewRecorder()
	fixture.engine.ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{"vip", "default"}, fixture.order)
	assert.Contains(t, w.Body.String(), "aW1hZ2U=")
	var token model.Token
	require.NoError(t, model.DB.First(&token, fixture.token.Id).Error)
	assert.Equal(t, 9950, token.RemainQuota)
	assert.Equal(t, 50, token.UsedQuota)
}

func TestAutoGroupRelayTimeoutDiscardsMetadataBeforeNextGroup(t *testing.T) {
	fixture := newAutoGroupRelayTest(t, func(group string, attempt int, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if group == "vip" {
			_, _ = io.WriteString(w, "data: {\"id\":\"discarded-id\",\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(4 * time.Second):
			}
			return
		}
		_, _ = io.WriteString(w, "data: {\"id\":\"kept-id\",\"choices\":[{\"delta\":{\"content\":\"answer\"},\"finish_reason\":null}]}\n\ndata: [DONE]\n\n")
	})
	response := fixture.request(t, "timeout-chain", true)
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, []string{"vip", "default"}, fixture.order)
	assert.Contains(t, response.Body.String(), "answer")
	assert.NotContains(t, response.Body.String(), "discarded-id")
}

func TestAutoGroupAttemptAllowsLargeCompletedImageEvents(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	attempt := service.BeginAutoGroupAttempt(c, time.Second)
	defer attempt.Finish()
	c.Header("Content-Type", "text/event-stream")
	payload := "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"" + strings.Repeat("A", 512<<10) + "\"}\n\n"
	n, err := io.WriteString(c.Writer, payload)
	require.NoError(t, err)
	assert.Equal(t, len(payload), n)
	assert.Equal(t, payload, w.Body.String(), "the metadata limit must never reject a normal image payload")
}

func TestAutoGroupAttemptDiscardsFailedResponseHeaders(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Header("X-Request-Id", "gateway-id")
	first := service.BeginAutoGroupAttempt(c, time.Second)
	c.Header("Content-Type", "text/event-stream")
	c.Header("Content-Length", "1")
	c.Header("Content-Encoding", "gzip")
	c.Header("X-Codex-Turn-State", "failed-provider")
	_, _ = io.WriteString(c.Writer, "data: {\"error\":{\"message\":\"failed\"}}\n\n")
	first.Finish()
	for _, name := range []string{"Content-Length", "Content-Encoding", "X-Codex-Turn-State"} {
		assert.Empty(t, c.Writer.Header().Get(name))
	}
	second := service.BeginAutoGroupAttempt(c, time.Second)
	defer second.Finish()
	c.Header("Content-Type", "text/event-stream")
	_, err := io.WriteString(c.Writer, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"success\"}\n\n")
	require.NoError(t, err)
	assert.Contains(t, w.Body.String(), "success")
	assert.Equal(t, "gateway-id", w.Header().Get("X-Request-Id"))
	assert.Empty(t, w.Header().Get("Content-Length"))
}

func TestAutoGroupRelaySkipsUnsafeJobProvidersBeforeSubmitting(t *testing.T) {
	for _, provider := range []int{constant.ChannelTypeCoze, constant.ChannelTypeReplicate, constant.ChannelTypeDify, constant.ChannelTypeXunfei, constant.ChannelTypeAws, constant.ChannelTypeTaskPlugin} {
		t.Run(strconv.Itoa(provider), func(t *testing.T) {
			fixture := newAutoGroupRelayTest(t, func(group string, attempt int, w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"safe"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
			})
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "auto-vip").Update("type", provider).Error)
			response := fixture.request(t, "native-job", false)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.Equal(t, []string{"default"}, fixture.order, "never submit a durable job while probing an automatic group")
		})
	}
}

func TestAutoGroupRelayStartedOutputDisablesFirstResponseDeadline(t *testing.T) {
	fixture := newAutoGroupRelayTest(t, func(group string, attempt int, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"started\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(1100 * time.Millisecond):
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"completed\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	})
	response := fixture.request(t, "long-output", true)
	assert.Equal(t, []string{"vip"}, fixture.order)
	assert.Contains(t, response.Body.String(), "started")
	assert.Contains(t, response.Body.String(), "completed", "the first-response timeout must not cap total generation time")
}

func TestAutoGroupRelayProtocolErrorBeforeOutputSwitches(t *testing.T) {
	fixture := newAutoGroupRelayTest(t, func(group string, attempt int, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if group == "vip" {
			_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"stream-start rejected\",\"type\":\"upstream_error\"}}\n\n")
			return
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	response := fixture.request(t, "protocol-failure", true)
	assert.Equal(t, []string{"vip", "default"}, fixture.order)
	assert.Contains(t, response.Body.String(), "answer")
	assert.NotContains(t, response.Body.String(), "stream-start rejected")
}

func TestAutoGroupRelayClientCancellationStopsSwitchingAndRefunds(t *testing.T) {
	started := make(chan struct{})
	fixture := newAutoGroupRelayTest(t, func(group string, attempt int, w http.ResponseWriter, r *http.Request) {
		if attempt == 1 {
			close(started)
		}
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"auto-routing-model","messages":[{"role":"user","content":"hello"}]}`)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	done := make(chan struct{})
	go func() { fixture.engine.ServeHTTP(httptest.NewRecorder(), r); close(done) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("upstream request did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled relay did not finish")
	}
	assert.Equal(t, []string{"vip"}, fixture.order)
	require.Eventually(t, func() bool {
		var user model.User
		var token model.Token
		return model.DB.First(&user, fixture.user.Id).Error == nil && model.DB.First(&token, fixture.token.Id).Error == nil && user.Quota == 10000 && token.RemainQuota == 10000
	}, time.Second, 10*time.Millisecond)
}

func TestRelayKeepAliveAcrossUpstreamRetries(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previousEnabled, previousInterval := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = true, 1
	t.Cleanup(func() {
		settings.PingIntervalEnabled, settings.PingIntervalSeconds = previousEnabled, previousInterval
	})
	service.InitHttpClient()
	var attempts atomic.Int32
	retryStarted, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		close(retryStarted)
		select {
		case <-release:
			_, _ = io.WriteString(w, "data: ok\n\n")
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	engine := gin.New()
	engine.POST("/v1/messages", func(c *gin.Context) {
		stop := helper.StartStreamKeepAlive(c, 10*time.Millisecond)
		defer stop()
		if !assert.NoError(t, http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(5*time.Second))) {
			return
		}
		info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{}}
		for range 2 {
			request, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, upstream.URL, strings.NewReader("{}"))
			if !assert.NoError(t, err) {
				return
			}
			response, err := channel.DoRequest(c, request, info)
			if !assert.NoError(t, err) {
				return
			}
			if response.StatusCode == http.StatusTooManyRequests {
				response.Body.Close()
				continue
			}
			_, _ = io.Copy(c.Writer, response.Body)
			response.Body.Close()
		}
	})
	gateway := httptest.NewServer(engine)
	defer gateway.Close()
	defer releaseOnce.Do(func() { close(release) })
	client := &http.Client{Timeout: 4 * time.Second}
	response, err := client.Post(gateway.URL+"/v1/messages", "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	defer response.Body.Close()
	select {
	case <-retryStarted:
	case <-time.After(time.Second):
		t.Fatal("the upstream retry did not start")
	}
	reader := bufio.NewReader(response.Body)
	for range 2 {
		line, readErr := reader.ReadString('\n')
		require.NoError(t, readErr)
		require.Equal(t, ": PING\n", line)
		line, readErr = reader.ReadString('\n')
		require.NoError(t, readErr)
		require.Equal(t, "\n", line)
	}
	releaseOnce.Do(func() { close(release) })
	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Contains(t, string(body), "data: ok\n\n")
	require.Equal(t, int32(2), attempts.Load())
}

func TestRelayKeepAlivePreservesValidationErrors(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previousEnabled := settings.PingIntervalEnabled
	settings.PingIntervalEnabled = true
	t.Cleanup(func() { settings.PingIntervalEnabled = previousEnabled })
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-20250514","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	Relay(c, types.RelayFormatClaude)
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
	require.NotContains(t, recorder.Body.String(), ": PING")
}

func TestStreamKeepAlivePreservesFastHTTPFailures(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previousEnabled, previousInterval := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = true, 60
	t.Cleanup(func() {
		settings.PingIntervalEnabled, settings.PingIntervalSeconds = previousEnabled, previousInterval
	})
	service.InitHttpClient()
	for _, status := range []int{http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":"request rejected"}`)
			}))
			defer upstream.Close()
			engine := gin.New()
			engine.POST("/v1/messages", func(c *gin.Context) {
				stop := helper.StartStreamKeepAlive(c, time.Minute)
				defer stop()
				request, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, upstream.URL, strings.NewReader("{}"))
				if !assert.NoError(t, err) {
					return
				}
				info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{}}
				response, err := channel.DoRequest(c, request, info)
				if !assert.NoError(t, err) {
					return
				}
				defer response.Body.Close()
				body, err := io.ReadAll(response.Body)
				if assert.NoError(t, err) {
					c.Header("Content-Type", "application/json")
					c.Data(response.StatusCode, "application/json", body)
				}
			})
			gateway := httptest.NewServer(engine)
			defer gateway.Close()
			client := &http.Client{Timeout: 4 * time.Second}
			response, err := client.Post(gateway.URL+"/v1/messages", "application/json", strings.NewReader("{}"))
			require.NoError(t, err)
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, status, response.StatusCode)
			require.Equal(t, "application/json", response.Header.Get("Content-Type"))
			require.JSONEq(t, `{"error":"request rejected"}`, string(body))
		})
	}
}

func TestRelayKeepAliveHonorsStreamSettings(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previousEnabled := settings.PingIntervalEnabled
	previousCount, previousMedia, previousNonStreamMedia := constant.CountToken, constant.GetMediaToken, constant.GetMediaTokenNotStream
	constant.CountToken, constant.GetMediaToken, constant.GetMediaTokenNotStream = true, true, true
	t.Cleanup(func() {
		settings.PingIntervalEnabled = previousEnabled
		constant.CountToken, constant.GetMediaToken, constant.GetMediaTokenNotStream = previousCount, previousMedia, previousNonStreamMedia
	})
	for _, test := range []struct {
		name    string
		enabled bool
		stream  bool
	}{
		{name: "ping disabled", enabled: false, stream: true},
		{name: "non-streaming", enabled: true, stream: false},
		{name: "fast streaming failure", enabled: true, stream: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			settings.PingIntervalEnabled = test.enabled
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			body := `{"model":"claude-sonnet-4-20250514","max_tokens":16,"stream":` + strconv.FormatBool(test.stream) + `,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"!"}}]}]}`
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-sonnet-4-20250514")
			Relay(c, types.RelayFormatClaude)
			require.Equal(t, http.StatusInternalServerError, recorder.Code)
			require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
			require.NotContains(t, recorder.Body.String(), ": PING")
			var response map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			require.Equal(t, "error", response["type"])
		})
	}
}

func TestRelayStreamErrorAfterKeepAlive(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI} {
		t.Run(string(format), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/stream", nil)
			helper.SetEventStreamHeaders(c)
			require.NoError(t, helper.PingData(c))
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://provider.example")
			common.SetContextKey(c, constant.ContextKeyUpstreamRequestOrigin, "https://provider.example")
			apiError := types.NewErrorWithStatusCode(errors.New("upstream rejected input at https://provider.example/v1/messages"), types.ErrorCodeBadResponseStatusCode, http.StatusBadRequest)
			writeRelayStreamError(c, format, apiError)
			require.Equal(t, http.StatusOK, recorder.Code)
			require.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
			require.Contains(t, recorder.Body.String(), "upstream rejected input")
			require.NotContains(t, recorder.Body.String(), "provider.example")
			status, ok := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
			require.True(t, ok)
			require.True(t, status.ResponseFailed(), "stream errors must not consume the successful-request rate limit")
			require.Equal(t, http.StatusBadRequest, status.OutcomeSnapshot().ErrorStatus)
			if format == types.RelayFormatClaude {
				require.Contains(t, recorder.Body.String(), "event: error\n")
			} else {
				require.Contains(t, recorder.Body.String(), "data: [DONE]")
			}
		})
	}
}

func TestStreamKeepAliveCancellation(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Request = httptest.NewRequest(http.MethodPost, "/stream", nil).WithContext(requestContext)
	stop := helper.StartStreamKeepAlive(c, time.Hour)
	cancel()
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("keepalive did not stop after client cancellation")
	}
	_, err := c.Writer.WriteString("data: done\n\n")
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(recorder.Body.String(), "data: done\n\n"))
}
