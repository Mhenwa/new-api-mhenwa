package channelstatus

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

const outputRateVersion = 1

// Sub-250 ms windows are commonly buffered bursts. Their delivery timing is
// too short to describe model generation speed; retain latency, omit speed.
const minOutputWindow = 250 * time.Millisecond

type streamOutputWindow struct {
	mu     sync.Mutex
	first  time.Time
	last   time.Time
	frames int
}

func (window *streamOutputWindow) Observe(payload []byte, at time.Time) {
	if !gjson.ValidBytes(payload) {
		return
	}
	value := gjson.ParseBytes(payload)
	content := false
	snapshot := false
	switch value.Get("type").String() {
	case "response.output_text.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta", "response.refusal.delta", "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		content = value.Get("delta").String() != ""
	case "response.output_text.done", "response.reasoning_text.done", "response.reasoning_summary_text.done":
		snapshot = true
		content = value.Get("text").String() != ""
	case "response.refusal.done":
		snapshot = true
		content = value.Get("refusal").String() != ""
	case "response.function_call_arguments.done":
		snapshot = true
		content = value.Get("arguments").String() != ""
	case "response.custom_tool_call_input.done":
		snapshot = true
		content = value.Get("input").String() != ""
	case "response.output_item.added", "response.output_item.done":
		snapshot = true
		content = hasResponsesOutputContent(value.Get("item"))
	case "response.completed", "response.done", "response.incomplete":
		snapshot = true
		for _, item := range value.Get("response.output").Array() {
			if hasResponsesOutputContent(item) {
				content = true
				break
			}
		}
	case "content_block_delta":
		for _, path := range []string{"delta.text", "delta.thinking", "delta.partial_json"} {
			if value.Get(path).String() != "" {
				content = true
				break
			}
		}
	default:
		for _, choice := range value.Get("choices").Array() {
			for _, path := range []string{"delta.content", "delta.reasoning_content", "delta.reasoning", "delta.refusal"} {
				part := choice.Get(path)
				if part.Type == gjson.String && part.String() != "" {
					content = true
				}
			}
			for _, call := range choice.Get("delta.tool_calls").Array() {
				if call.Get("function.arguments").String() != "" {
					content = true
				}
			}
		}
		for _, candidate := range value.Get("candidates").Array() {
			for _, part := range candidate.Get("content.parts").Array() {
				if part.Get("text").String() != "" {
					content = true
				}
			}
		}
	}
	if !content {
		return
	}
	window.mu.Lock()
	defer window.mu.Unlock()
	// Some providers deliver complete output without deltas. Its arrival is
	// measurable, but repeated snapshots must not extend a generation window.
	if snapshot && !window.first.IsZero() {
		return
	}
	if window.first.IsZero() {
		window.first = at
	}
	window.last = at
	window.frames++
}

func hasResponsesOutputContent(item gjson.Result) bool {
	switch item.Get("type").String() {
	case "function_call":
		return item.Get("arguments").String() != ""
	case "custom_tool_call":
		return item.Get("input").String() != ""
	case "message":
		for _, part := range item.Get("content").Array() {
			if part.Get("text").String() != "" || part.Get("refusal").String() != "" {
				return true
			}
		}
	case "reasoning":
		for _, part := range item.Get("summary").Array() {
			if part.Get("text").String() != "" {
				return true
			}
		}
	}
	return false
}

func (window *streamOutputWindow) Snapshot() (first, last time.Time, frames int) {
	window.mu.Lock()
	defer window.mu.Unlock()
	return window.first, window.last, window.frames
}

// This is an estimate from upstream output usage and content delivery timing,
// not a count of wire chunks as tokens. The initial chunk is part of the usage
// numerator; without per-chunk usage its exact token contribution is unknown.
// Role, heartbeat, usage-only and terminal frames do not extend the window.
func observedOutputSpeed(window relaycommon.ChannelStatusOutputObserver, tokens int64) float64 {
	if window == nil || tokens <= 0 {
		return 0
	}
	first, last, frames := window.Snapshot()
	if frames < 2 || first.IsZero() || last.Sub(first) < minOutputWindow {
		return 0
	}
	return float64(tokens) / last.Sub(first).Seconds()
}

// AttachRelayObserver starts fresh for every channel attempt, including retries
// in the same group. Probe calls collect their own loopback measurements.
func AttachRelayObserver(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	info.ChannelStatusOutput = nil
	if !info.IsStream || !RedisAvailable() {
		return
	}
	targets, err := LoadTargets()
	if err != nil || isProbeToken(targets, info.TokenId) {
		return
	}
	if info.OriginModelName != "" && isMonitoredGroup(targets, info.UsingGroup) {
		info.ChannelStatusOutput = &streamOutputWindow{}
	}
}

func RecordRelayResult(info *relaycommon.RelayInfo, apiErr *types.NewAPIError) {
	if info == nil || !IsConfigured() || !RedisAvailable() {
		return
	}
	outcome := perfmetrics.ClassifyRelayOutcome(nil, info, apiErr)
	if outcome == perfmetrics.OutcomeIgnored {
		return
	}
	now := time.Now()
	started := info.StartTime
	if started.IsZero() {
		started = now
	}
	latencyMs := max(int64(0), now.Sub(started).Milliseconds())
	hasTTFT := info.IsStream && info.HasSendResponse()
	ttftMs := int64(0)
	if hasTTFT && info.ChannelStatusOutput == nil {
		ttftMs = max(int64(0), info.FirstResponseTime.Sub(started).Milliseconds())
	}
	tps := float64(0)
	if info.ChannelStatusOutput != nil {
		first, _, _ := info.ChannelStatusOutput.Snapshot()
		if !first.IsZero() {
			ttftMs = max(int64(0), first.Sub(started).Milliseconds())
		}
		if outcome == perfmetrics.OutcomeSuccess {
			tps = observedOutputSpeed(info.ChannelStatusOutput, info.PerformanceOutputTokens)
		}
	}
	status := "healthy"
	var failure *ObservationError
	if outcome == perfmetrics.OutcomeFailure {
		status = "error"
		failure = relayFailureDetail(info, apiErr)
	}
	outputTokens := max(int64(0), info.PerformanceOutputTokens)
	observationID := ""
	activeOwnerID := ""
	activeRequestID := ""
	if info.RequestId != "" {
		activeOwnerID, _ = currentActiveOwnerID()
		if activeOwnerID != "" {
			activeRequestID = activeRequestMember(activeOwnerID, info.RequestId)
		}
	}
	if info.RequestId != "" {
		identity := sha256.Sum256([]byte("real:" + info.RequestId))
		observationID = hex.EncodeToString(identity[:])
	}
	_ = RecordRealSample(info.UsingGroup, info.OriginModelName, info.TokenId, Sample{
		ID: observationID, Status: status, ObservedAt: now.Unix(), OrderMS: now.UnixMilli(), StartedAt: started.Unix(), TTFTMs: ttftMs,
		LatencyMs: latencyMs, TPS: tps, OutputTokens: &outputTokens, OutputRateVersion: outputRateVersion,
		ErrorDetail: failure, activeRequestID: activeRequestID,
	})
}
