package service

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/relaytrace"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
)

const autoGroupRoutingContextKey = "auto_group_routing"

// AutoGroupRouting owns a logical request's two ordered passes. It deliberately
// does not share the legacy per-group retry counter or channel-affinity keys.
type AutoGroupRouting struct {
	groups       []string
	model        string
	index        int
	round        int
	failures     map[int]*types.NewAPIError
	timeout      time.Duration
	affinity     time.Duration
	correlation  autoGroupCorrelation
	version      int64
	observed     int64
	cacheHealthy bool
}

func AutoGroupRoutingFromContext(c *gin.Context) *AutoGroupRouting {
	if c == nil {
		return nil
	}
	value, _ := c.Get(autoGroupRoutingContextKey)
	routing, _ := value.(*AutoGroupRouting)
	return routing
}

// EnsureAutoGroupRouting snapshots the policy after hard pins have won. Zero
// timeout is the persisted legacy mode and never changes its routing behavior.
func EnsureAutoGroupRouting(c *gin.Context, modelName string) *AutoGroupRouting {
	if c == nil || common.GetContextKeyString(c, constant.ContextKeyTokenGroup) != "auto" {
		return nil
	}
	seconds := common.GetContextKeyInt(c, constant.ContextKeyTokenAutoGroupTimeoutSeconds)
	if seconds <= 0 {
		return nil
	}
	if _, pinned, _ := GetChannelConstraints(c).ResolvedPin(); pinned {
		return nil
	}
	if existing := AutoGroupRoutingFromContext(c); existing != nil && existing.model == modelName {
		return existing
	}
	groups := setting.GetAutoGroups()
	value, custom := common.GetContextKey(c, constant.ContextKeyTokenAutoGroups)
	if custom {
		groups, _ = value.([]string)
	}
	snapshot := make([]string, 0, len(groups))
	usable := 0
	for _, group := range groups {
		if slices.Contains(snapshot, group) {
			continue
		}
		if IsUserSelectableGroup(common.GetContextKeyString(c, constant.ContextKeyUserGroup), group) {
			if custom && usable >= setting.GetMaxTokenAutoGroups() {
				break
			}
			usable++
		}
		snapshot = append(snapshot, group)
	}
	routing := &AutoGroupRouting{
		groups: snapshot, model: modelName, failures: make(map[int]*types.NewAPIError),
		timeout:  time.Duration(min(seconds, 3600)) * time.Second,
		affinity: time.Duration(min(max(common.GetContextKeyInt(c, constant.ContextKeyTokenAutoGroupAffinitySeconds), 0), 86400)) * time.Second,
	}
	c.Set(autoGroupRoutingContextKey, routing)
	if routing.affinity <= 0 {
		return routing
	}
	routing.correlation = autoGroupRequestCorrelation(c, modelName, snapshot, seconds, int(routing.affinity/time.Second))
	if routing.correlation.scope == "" {
		return routing
	}
	binding, version, now, err := beginAutoGroupAffinity(routing.correlation.lookupKey)
	if err != nil {
		// Cache outages must behave like a new request, including on another node.
		return routing
	}
	routing.version, routing.observed, routing.cacheHealthy = version, binding.Version, true
	if binding.Group == "" || binding.Version <= 0 || binding.SucceededAt <= 0 || now-binding.SucceededAt > routing.affinity.Microseconds() || now < binding.SucceededAt {
		return routing
	}
	if routing.correlation.history && (binding.HistoryCount <= 0 || binding.HistoryCount >= len(routing.correlation.historyHashes)-1 ||
		binding.HistoryHash != autoGroupHistoryPrefixHash(routing.correlation.historyHashes, binding.HistoryCount) ||
		(routing.correlation.historyRoles[binding.HistoryCount] != "assistant" && routing.correlation.historyRoles[binding.HistoryCount] != "model")) {
		return routing
	}
	if index := slices.Index(snapshot, binding.Group); index >= 0 && IsUserSelectableGroup(common.GetContextKeyString(c, constant.ContextKeyUserGroup), binding.Group) {
		routing.index = index
	}
	return routing
}

func (r *AutoGroupRouting) Timeout() time.Duration { return r.timeout }

func (r *AutoGroupRouting) CurrentGroup() string {
	if r.Exhausted() {
		return ""
	}
	return r.groups[r.index]
}

func (r *AutoGroupRouting) Exhausted() bool {
	return r == nil || len(r.groups) == 0 || r.round >= 2
}

// Advance records the selected group's error and moves to exactly one next
// group. A cached group shortens only the first pass; pass two starts at zero.
func (r *AutoGroupRouting) Advance(err *types.NewAPIError) bool {
	if r.Exhausted() {
		return false
	}
	if err != nil {
		r.failures[r.index] = err
	}
	r.index++
	if r.index == len(r.groups) {
		r.round++
		r.index = 0
	}
	return !r.Exhausted()
}

func (r *AutoGroupRouting) SelectNextAvailableChannel(c *gin.Context, modelName string, filters []dto.ChannelFilter) (*model.Channel, string, error) {
	if !autoGroupRouteSupportsReplay(c) {
		return nil, "auto", types.NewErrorWithStatusCode(errors.New("Automatic groups support standard HTTP relay endpoints only; use a fixed-group key for this endpoint. 自动分组仅支持普通 HTTP 转发接口；此接口请使用固定分组令牌。"), types.ErrorCode("auto_group_unsupported_endpoint"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	for !r.Exhausted() {
		group := r.CurrentGroup()
		if !IsUserSelectableGroup(common.GetContextKeyString(c, constant.ContextKeyUserGroup), group) {
			r.Advance(types.NewErrorWithStatusCode(errors.New("The configured group is unavailable or unauthorized"), types.ErrorCode("auto_group_forbidden"), http.StatusServiceUnavailable))
			continue
		}
		channel, err := model.GetRandomSatisfiedChannel(group, modelName, 0, filters)
		if err != nil || channel == nil {
			// Database internals and channel credentials are not safe public errors.
			r.Advance(types.NewErrorWithStatusCode(errors.New("No available channel in the configured group for this model"), types.ErrorCode("auto_group_unavailable"), http.StatusServiceUnavailable))
			continue
		}
		if !AutoGroupChannelSupportsReplay(channel.Type) {
			r.Advance(types.NewErrorWithStatusCode(errors.New("This provider requires a fixed-group key because its job, workflow, SDK or socket transport cannot be safely replayed"), types.ErrorCode("auto_group_unsupported_channel"), http.StatusServiceUnavailable))
			continue
		}
		common.SetContextKey(c, constant.ContextKeyAutoGroup, group)
		return channel, group, nil
	}
	return nil, "auto", r.FinalError(c)
}

func autoGroupRouteSupportsReplay(c *gin.Context) bool {
	if c.Request == nil || c.Request.URL == nil || c.Request.Method != http.MethodPost || strings.EqualFold(c.Request.Header.Get("Upgrade"), "websocket") {
		return false
	}
	// Claude's ordinary HTTP messages endpoint is not assigned a RelayMode
	// by Path2RelayMode; its controller uses RelayFormatClaude directly.
	if c.Request.URL.Path == "/v1/messages" {
		return true
	}
	if relayconstant.Path2RelayMode(c.Request.URL.Path) == relayconstant.RelayModeGemini {
		for _, suffix := range []string{":generateContent", ":streamGenerateContent", ":embedContent", ":batchEmbedContents"} {
			if strings.HasSuffix(c.Request.URL.Path, suffix) {
				return true
			}
		}
		return false
	}
	switch relayconstant.Path2RelayMode(c.Request.URL.Path) {
	case relayconstant.RelayModeChatCompletions, relayconstant.RelayModeCompletions,
		relayconstant.RelayModeEmbeddings, relayconstant.RelayModeModerations, relayconstant.RelayModeEdits,
		relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits,
		relayconstant.RelayModeAudioSpeech, relayconstant.RelayModeAudioTranscription, relayconstant.RelayModeAudioTranslation,
		relayconstant.RelayModeRerank, relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact,
		relayconstant.RelayModeAlphaSearch, relayconstant.RelayModeToolsSearch, relayconstant.RelayModeToolsFetch:
		return true
	default:
		return false
	}
}

// FinalError keeps the last configured group's safe original error, even when
// that group had no channel. The Chinese half explains known codes/statuses;
// it does not pretend to machine-translate arbitrary provider prose.
func (r *AutoGroupRouting) FinalError(c *gin.Context) *types.NewAPIError {
	last := (*types.NewAPIError)(nil)
	if len(r.groups) > 0 {
		last = r.failures[len(r.groups)-1]
	}
	if last == nil {
		last = types.NewErrorWithStatusCode(errors.New("No available configured group for this request"), types.ErrorCode("auto_group_unavailable"), http.StatusServiceUnavailable)
	}
	message := last.MaskSensitiveError(common.UpstreamAddresses(c)...)
	if chars := []rune(message); len(chars) > 2048 {
		message = string(chars[:2048]) + "…"
	}
	translation := "上游请求失败；英文错误详情见上文。"
	switch last.GetErrorCode() {
	case types.ErrorCode("auto_group_forbidden"):
		translation = "配置的最后分组不可用或已无访问权限。"
	case types.ErrorCode("auto_group_unavailable"), types.ErrorCodeGetChannelFailed, types.ErrorCodeModelNotFound:
		translation = "配置的最后分组没有可用于此模型的渠道。"
	case types.ErrorCodeChannelResponseTimeExceeded:
		translation = "等待上游首次业务响应超时。"
	case types.ErrorCode("auto_group_unsupported_channel"):
		translation = "此渠道使用任务、工作流、SDK 或独立连接，无法安全自动切组；请使用固定分组令牌。"
	default:
		switch last.StatusCode {
		case 400:
			translation = "上游拒绝了请求参数；英文错误详情见上文。"
		case 401, 403:
			translation = "上游身份验证或访问权限失败；英文错误详情见上文。"
		case 408, 504, 524:
			translation = "上游请求超时；英文错误详情见上文。"
		case 429:
			translation = "上游请求受到速率或配额限制；英文错误详情见上文。"
		case 500, 502, 503:
			translation = "上游服务暂时不可用；英文错误详情见上文。"
		}
	}
	group := "(none)"
	if len(r.groups) > 0 {
		group = r.groups[len(r.groups)-1]
	}
	text := fmt.Sprintf("All available groups failed. Last configured group error (%s): %s\n\n所有可用分组均失败。配置的最后分组（%s）错误：%s", group, message, group, translation)
	status := last.StatusCode
	if status < 400 || status > 599 {
		status = http.StatusServiceUnavailable
	}
	return types.NewErrorWithStatusCode(errors.New(text), types.ErrorCode("auto_groups_exhausted"), status, types.ErrOptionWithSkipRetry())
}

// RememberSuccess is called only after the owning transport has verified a
// successful protocol completion. Failed/partial streams never extend affinity.
func (r *AutoGroupRouting) RememberSuccess(c *gin.Context, info *relaycommon.RelayInfo) {
	if r.Exhausted() || info == nil || !r.cacheHealthy || r.affinity <= 0 || !slices.Contains(r.groups, info.UsingGroup) ||
		!IsUserSelectableGroup(common.GetContextKeyString(c, constant.ContextKeyUserGroup), info.UsingGroup) {
		return
	}
	if stream := info.StreamStatus; stream != nil && (!stream.IsNormalEnd() || stream.HasErrors() || stream.ResponseOutcome() != "" && stream.ResponseOutcome() != "completed") {
		return
	}
	if info.StreamStatus != nil {
		outcome := info.StreamStatus.OutcomeSnapshot()
		if outcome.ExpectsTerminal && outcome.Response != relaycommon.ResponseOutcomeCompleted {
			return
		}
	}
	var last relaytrace.AttemptSnapshot
	if c != nil && c.Request != nil {
		if trace := relaytrace.FromContext(c.Request.Context()); trace != nil {
			attempts := trace.Snapshot().Attempts
			if len(attempts) > 0 {
				last = attempts[len(attempts)-1]
				if last.Status >= 400 || info.GetChannelID() != 0 && last.ChannelID != info.GetChannelID() ||
					last.ResponseOutcome != "" && last.ResponseOutcome != "completed" ||
					last.TerminalEvent == "response.failed" || last.TerminalEvent == "response.incomplete" ||
					last.TerminalEvent == "response.cancelled" || last.TerminalEvent == "response.canceled" || last.TerminalEvent == "error" {
					return
				}
			}
		}
	}
	binding := autoGroupBinding{Version: r.version, Group: info.UsingGroup, HistoryCount: len(r.correlation.historyHashes)}
	if r.correlation.history {
		binding.HistoryHash = autoGroupHistoryPrefixHash(r.correlation.historyHashes, binding.HistoryCount)
	}
	if r.correlation.writeKey != "" {
		if err := rememberAutoGroupAffinity(r.correlation.writeKey, binding, r.observed, r.correlation.history, r.affinity); err != nil {
			return
		}
	}
	// Never search earlier attempts: a prior failed response may have an ID
	// while the successful last attempt did not expose one.
	if last.ResponseObjectID == "" {
		return
	}
	alias := r.correlation.scope + ":response:" + autoGroupFingerprint(last.ResponseObjectID)
	_ = rememberAutoGroupAffinity(alias, binding, 0, false, r.affinity)
}

// Route names are stable across model names and streaming query parameters.
func autoGroupRouteFamily(path string) string {
	path = strings.TrimSuffix(path, "/")
	if strings.HasPrefix(path, "/pg/") {
		path = "/v1/" + strings.TrimPrefix(path, "/pg/")
	}
	if strings.Contains(path, "/models/") && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")) {
		return "gemini-content"
	}
	return path
}
