package channelstatus

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/go-redis/redis/v8"
)

var errProbeCanceledByReal = errors.New("probe canceled by real request")

const (
	probeUserAgent             = "NewAPI-StatusProbe"
	availabilityCheckUserAgent = "NewAPI-AvailabilityCheck/1.0"
)

// dsh raises a Responses output budget below 16 tokens before it issues the
// request, so a smaller probe budget would exercise a request no real client
// sends. The chat protocol keeps the configured budget unchanged.
const probeMinResponsesOutputTokens = 16

// Some channels sit behind a client gate that only serves requests whose
// instructions carry the Codex client prompt; every other body, including the
// generic availability sentence, is refused with an HTTP 403 that says nothing
// about channel health. The codex fixture therefore sends the prompt exactly as
// the client does, and 180 characters are enough for that signature. Requests
// keep the monitor user agent, so this never impersonates the client upstream.
const probeCodexInstructions = "You are a coding agent running in the Codex CLI, a terminal-based coding assistant. Codex CLI is an open source project led by OpenAI. You are expected to be precise, safe, and hel"

// MarkProbeUpstream identifies scheduled HTTP probes to the provider. Only the
// configured monitor identity is propagated, never an arbitrary inbound user
// agent. The internal loopback marker remains independent of that identity.
func MarkProbeUpstream(request *http.Request, tokenID int, group, model string, header http.Header) {
	if request == nil || request.URL == nil || request.Method != http.MethodPost || request.UserAgent() != probeUserAgent || tokenID <= 0 {
		return
	}
	host, _, err := net.SplitHostPort(request.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return
	}
	targets, err := LoadTargets()
	if err != nil {
		return
	}
	target, exists := findTarget(targets, group, model)
	if !exists || target.ProbeTokenID != tokenID {
		return
	}
	path := "/v1/chat/completions"
	if target.ProbeProtocol == ProbeProtocolResponses {
		path = "/v1/responses"
	}
	if request.URL.Path == path {
		header.Set("User-Agent", probeUserAgent)
		if target.ProbeClient == ProbeClientAvailabilityCheck {
			header.Set("User-Agent", availabilityCheckUserAgent)
		}
	}
}

var releaseProbeLockScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1], KEYS[2])
end
return 0
`)

type streamChunk struct {
	Type    string          `json:"type"`
	Delta   string          `json:"delta"`
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
	Response *struct {
		Status string          `json:"status"`
		Error  json.RawMessage `json:"error"`
		Usage  struct {
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	} `json:"response"`
}

func ProbeAll(ctx context.Context) error {
	targets, err := LoadTargets()
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return nil
	}
	if !RedisAvailable() {
		return errors.New("channel status requires Redis")
	}
	if err := common.RDB.Ping(ctx).Err(); err != nil {
		return errors.New("channel status Redis check failed")
	}

	var probeErrors []error
	for _, target := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := probeIfDue(ctx, target, time.Now()); err != nil {
			probeErrors = append(probeErrors, fmt.Errorf("%s/%s: %w", target.Group, target.Model, err))
		}
	}
	return errors.Join(probeErrors...)
}

func probeIfDue(ctx context.Context, target Target, now time.Time) error {
	due, err := targetNeedsProbe(ctx, target, now)
	if err != nil || !due {
		return err
	}
	current, err := LoadTargets()
	if err != nil {
		return err
	}
	configured, exists := findTarget(current, target.Group, target.Model)
	if !exists || configured != target {
		return nil
	}

	lockKey := redisKey(target.Group, target.Model, "probe-lock")
	lockValue, err := newProbeLockValue()
	if err != nil {
		return err
	}
	locked, err := common.RDB.SetNX(ctx, lockKey, lockValue, time.Duration(target.TimeoutSeconds+30)*time.Second).Result()
	if err != nil || !locked {
		return err
	}
	cancelKey := redisKey(target.Group, target.Model, "probe-cancel")
	defer releaseProbeLock(lockKey, cancelKey, lockValue)

	// A different master or a real request may have completed while the lease
	// was acquired. Recheck the same idle deadline under the distributed lease.
	due, err = targetNeedsProbe(ctx, target, time.Now())
	if err != nil || !due {
		return err
	}

	probeStarted := time.Now()
	sample, probeErr := runProbe(ctx, target, probeStarted, lockValue)
	if errors.Is(probeErr, errProbeCanceledByReal) {
		return nil
	}
	if probeErr != nil {
		sample.Status = "error"
		if !errors.As(probeErr, &sample.ErrorDetail) {
			sample.ErrorDetail = &ObservationError{Code: "PROBE_FAILED", Message: "probe failed"}
		}
	}
	if sample.ObservedAt == 0 {
		sample.ObservedAt = time.Now().Unix()
	}
	if sample.OrderMS == 0 {
		sample.OrderMS = time.Now().UnixMilli()
	}
	if sample.LatencyMs == 0 {
		sample.LatencyMs = time.Since(probeStarted).Milliseconds()
	}
	latestRealStart, err := lastRealStartAt(ctx, target.Group, target.Model)
	if err != nil {
		return err
	}
	if latestRealStart >= probeStarted.UnixMilli() {
		return nil
	}
	if err := RecordProbeSample(target.Group, target.Model, sample); err != nil {
		// Keep a bounded retry cooldown even when recording is unavailable.
		_ = setLastCheck(ctx, target.Group, target.Model, time.Now())
		return err
	}
	if err := setLastCheck(ctx, target.Group, target.Model, time.Now()); err != nil {
		return err
	}
	return probeErr
}

func runProbe(parent context.Context, target Target, started time.Time, lockValue string) (Sample, error) {
	sample := Sample{ID: lockValue, Source: "probe", StartedAt: started.Unix()}
	token, err := model.GetTokenById(target.ProbeTokenID)
	if err != nil || token == nil {
		return sample, &ObservationError{Code: "PROBE_TOKEN_UNAVAILABLE", Message: "probe token is unavailable"}
	}
	if err := ValidateProbeToken(token, target); err != nil {
		return sample, err
	}
	latestRealStart, err := lastRealStartAt(parent, target.Group, target.Model)
	if err != nil {
		return sample, err
	}
	if latestRealStart >= started.UnixMilli() {
		return sample, errors.New("real request started before probe")
	}

	port := os.Getenv("PORT")
	if port == "" {
		if common.Port == nil || *common.Port <= 0 {
			return sample, &ObservationError{Code: "PROBE_LOCAL_PORT_UNAVAILABLE", Message: "local API port is unavailable"}
		}
		port = strconv.Itoa(*common.Port)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return sample, &ObservationError{Code: "PROBE_LOCAL_PORT_INVALID", Message: "local API port is invalid"}
	}
	requestCtx, cancel := context.WithTimeout(parent, time.Duration(target.TimeoutSeconds)*time.Second)
	defer cancel()
	stopCancellationPoll := make(chan struct{})
	go pollProbeCancellation(requestCtx, cancel, redisKey(target.Group, target.Model, "probe-cancel"), lockValue, stopCancellationPoll)
	defer close(stopCancellationPoll)
	request, err := newProbeRequest(requestCtx, target, port, token.Key)
	if err != nil {
		return sample, err
	}
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return sample, &ObservationError{Code: "PROBE_TRANSPORT_UNAVAILABLE", Message: "default HTTP transport is unavailable"}
	}
	transport = transport.Clone()
	transport.Proxy = nil
	client := &http.Client{
		Timeout:   time.Duration(target.TimeoutSeconds) * time.Second,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		sample.ObservedAt = time.Now().Unix()
		sample.OrderMS = time.Now().UnixMilli()
		sample.LatencyMs = time.Since(started).Milliseconds()
		if requestCtx.Err() == context.Canceled {
			cancelCheckCtx, cancelCheck := context.WithTimeout(context.Background(), 100*time.Millisecond)
			cancelValue, cancelErr := common.RDB.Get(cancelCheckCtx, redisKey(target.Group, target.Model, "probe-cancel")).Result()
			cancelCheck()
			if cancelErr == nil && cancelValue == lockValue {
				return sample, errProbeCanceledByReal
			}
		}
		if errors.Is(requestCtx.Err(), context.DeadlineExceeded) {
			return sample, &ObservationError{Code: "PROBE_TIMEOUT", Message: "probe request timed out"}
		}
		return sample, &ObservationError{Code: "PROBE_REQUEST_FAILED", Message: "probe request failed"}
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		sample.ObservedAt = time.Now().Unix()
		sample.OrderMS = time.Now().UnixMilli()
		sample.LatencyMs = time.Since(started).Milliseconds()
		return sample, probeHTTPError(response.Body, response.StatusCode)
	}

	measurement, err := readProbeStream(response.Body, target.ProbeProtocol)
	finished := time.Now()
	sample.ObservedAt = finished.Unix()
	sample.OrderMS = finished.UnixMilli()
	sample.LatencyMs = finished.Sub(started).Milliseconds()
	sample.OutputTokens = &measurement.completionTokens
	if err != nil {
		return sample, err
	}
	sample.Status = "healthy"
	firstOutputAt, _, _ := measurement.outputWindow.Snapshot()
	sample.TTFTMs = firstOutputAt.Sub(started).Milliseconds()
	sample.TPS = observedOutputSpeed(measurement.outputWindow, measurement.completionTokens)
	sample.OutputRateVersion = outputRateVersion
	return sample, nil
}

// The request uses the normal authenticated relay, preserving the configured
// group routing and protocol instead of directly testing a selected channel.
func newProbeRequest(ctx context.Context, target Target, port, tokenKey string) (*http.Request, error) {
	targets := []Target{target}
	if err := ValidateTargets(targets); err != nil {
		return nil, err
	}
	target = targets[0]
	const prompt = "Reply with one short word: OK"
	const instructions = "This is an automated New API availability check."
	path := "/v1/chat/completions"
	body := map[string]any{
		"model": target.Model, "stream": true,
		"stream_options": map[string]bool{"include_usage": true},
		"max_tokens":     target.MaxOutputTokens,
	}
	messagesField, partType := "messages", "text"
	if target.ProbeProtocol == ProbeProtocolResponses {
		path = "/v1/responses"
		messagesField, partType = "input", "input_text"
		body = map[string]any{
			"model": target.Model, "stream": true,
			"max_output_tokens": target.MaxOutputTokens,
		}
	}
	// These synthetic fixtures exercise text blocks and instruction placement
	// using the selected protocol. The scheduler is always the HTTP client.
	user := map[string]any{"role": "user", "content": prompt}
	var messages []map[string]any
	switch target.ProbeClient {
	case ProbeClientCodex:
		user["content"] = []map[string]string{{"type": partType, "text": prompt}}
		if target.ProbeProtocol == ProbeProtocolResponses {
			body["instructions"] = probeCodexInstructions
		} else {
			messages = append(messages, map[string]any{"role": "developer", "content": probeCodexInstructions})
		}
	case ProbeClientClaudeCode:
		user["content"] = []map[string]string{{"type": partType, "text": prompt}}
		messages = append(messages, map[string]any{"role": "system", "content": instructions})
	case ProbeClientOpenCode:
		messages = append(messages, map[string]any{"role": "system", "content": instructions})
	case ProbeClientDsh:
		// dsh keeps its instruction as a developer message in both protocols,
		// leaves the chat prompt a plain string, sends Responses content as
		// input_text parts, disables storage and names the chat output cap
		// max_completion_tokens. Only the body is simulated: dsh keeps the
		// existing monitor user agent upstream.
		body["store"] = false
		messages = append(messages, map[string]any{"role": "developer", "content": instructions})
		if target.ProbeProtocol == ProbeProtocolResponses {
			user["content"] = []map[string]string{{"type": partType, "text": prompt}}
			body["max_output_tokens"] = max(target.MaxOutputTokens, probeMinResponsesOutputTokens)
		} else {
			delete(body, "max_tokens")
			body["max_completion_tokens"] = target.MaxOutputTokens
		}
	}
	body[messagesField] = append(messages, user)
	encoded, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	endpoint := (&url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", port), Path: path}).String()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+tokenKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", probeUserAgent)
	return request, nil
}

type probeStreamMeasurement struct {
	firstContentAt   time.Time
	completionTokens int64
	outputWindow     *streamOutputWindow
	sawTerminal      bool
}

func readProbeStream(body io.Reader, protocol string) (probeStreamMeasurement, error) {
	const maxEventBytes = 64 * 1024
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), maxEventBytes)
	measurement := probeStreamMeasurement{outputWindow: &streamOutputWindow{}}
	var data strings.Builder
	namedEvent := ""
	eventBytes := 0
	hasData := false
	complete := false
	for scanner.Scan() {
		line := scanner.Text() // ScanLines accepts both LF and CRLF.
		if line == "" {
			if hasData {
				var err error
				complete, err = measurement.inspectEvent(data.String(), namedEvent, protocol)
				if err != nil {
					return measurement, err
				}
				if complete {
					break
				}
			}
			data.Reset()
			namedEvent = ""
			eventBytes = 0
			hasData = false
			continue
		}
		eventBytes += len(line) + 1
		if eventBytes > maxEventBytes {
			return measurement, &ObservationError{Code: "PROBE_EVENT_TOO_LARGE", Message: "probe stream read failed: event exceeds size limit"}
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			namedEvent = value
		case "data":
			if hasData {
				data.WriteByte('\n')
			}
			data.WriteString(value)
			hasData = true
		}
	}
	if !complete {
		if err := scanner.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return measurement, &ObservationError{Code: "PROBE_TIMEOUT", Message: "probe request timed out"}
			}
			return measurement, &ObservationError{Code: "PROBE_STREAM_READ_FAILED", Message: "probe stream read failed"}
		}
		// Preserve compatibility with endpoints whose final event ends at EOF
		// rather than a blank line. Partial JSON or missing terminals still fail.
		if hasData {
			if _, err := measurement.inspectEvent(data.String(), namedEvent, protocol); err != nil {
				return measurement, err
			}
		}
	}
	if !measurement.sawTerminal {
		return measurement, &ObservationError{Code: "PROBE_MISSING_TERMINAL", Message: "probe stream ended without a valid terminal event"}
	}
	if measurement.firstContentAt.IsZero() {
		return measurement, &ObservationError{Code: "PROBE_NO_TEXT", Message: "probe completed without text output"}
	}
	return measurement, nil
}

// inspectEvent handles a complete SSE event. Its result tells the reader when
// the protocol is complete; Chat finish reasons are not enough to stop because
// a later event may carry usage, while Responses completed already carries it.
func (measurement *probeStreamMeasurement) inspectEvent(data, namedEvent, protocol string) (bool, error) {
	data = strings.TrimSpace(data)
	if data == "[DONE]" {
		if protocol != ProbeProtocolResponses {
			measurement.sawTerminal = true
		}
		return true, nil
	}
	var chunk streamChunk
	if !strings.HasPrefix(data, "{") || common.UnmarshalJsonStr(data, &chunk) != nil {
		return false, &ObservationError{Code: "PROBE_INVALID_EVENT", Message: "probe stream ended without a valid terminal event"}
	}
	if chunk.Type == "error" || namedEvent == "error" || len(chunk.Error) > 0 && string(chunk.Error) != "null" {
		return false, probeStreamFailure(data, "PROBE_STREAM_ERROR", "probe stream reported an error")
	}
	at := time.Now()
	payload := []byte(data)
	if protocol == ProbeProtocolResponses && chunk.Type == "" && namedEvent != "" {
		// Some compatible endpoints put the type only on the SSE event line.
		// Normalize it for the shared timing observer; no response is relayed.
		chunk.Type = namedEvent
		payload, _ = common.Marshal(chunk)
	}
	measurement.outputWindow.Observe(payload, at)
	if protocol == ProbeProtocolResponses {
		switch chunk.Type {
		case "error", "response.error", "response.failed", "response.incomplete", "response.canceled", "response.cancelled":
			return false, probeStreamFailure(data, "PROBE_RESPONSE_FAILED", "probe stream reported an unsuccessful response")
		case "response.output_text.delta":
			if chunk.Delta != "" && measurement.firstContentAt.IsZero() {
				measurement.firstContentAt = at
			}
		case "response.completed", "response.done":
			if chunk.Response == nil || chunk.Response.Status != "completed" ||
				len(chunk.Response.Error) > 0 && string(chunk.Response.Error) != "null" {
				return false, probeStreamFailure(data, "PROBE_RESPONSE_FAILED", "probe stream reported an unsuccessful response")
			}
			measurement.completionTokens = max(measurement.completionTokens, chunk.Response.Usage.OutputTokens)
			measurement.sawTerminal = true
			return true, nil
		}
		return false, nil
	}
	measurement.completionTokens = max(measurement.completionTokens, chunk.Usage.CompletionTokens)
	for _, choice := range chunk.Choices {
		if choice.Delta.Content != "" && measurement.firstContentAt.IsZero() {
			measurement.firstContentAt = at
		}
		if choice.FinishReason != nil {
			switch *choice.FinishReason {
			case "stop", "length":
				measurement.sawTerminal = true
			case "content_filter":
				return false, &ObservationError{Code: "PROBE_FINISH_CONTENT_FILTER", Message: "probe stream reported an unsuccessful finish (content_filter)"}
			case "tool_calls", "function_call":
				return false, &ObservationError{Code: "PROBE_FINISH_TOOL_CALL", Message: "probe stream reported an unsuccessful finish (tool call)"}
			case "error":
				return false, &ObservationError{Code: "PROBE_FINISH_ERROR", Message: "probe stream reported an unsuccessful finish (error)"}
			default:
				return false, &ObservationError{Code: "PROBE_UNSUCCESSFUL_FINISH", Message: "probe stream reported an unsuccessful finish"}
			}
		}
	}
	return false, nil
}

func newProbeLockValue() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

func pollProbeCancellation(ctx context.Context, cancel context.CancelFunc, key, expectedValue string, stop <-chan struct{}) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-ticker.C:
			probeCtx, probeCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			value, err := common.RDB.Get(probeCtx, key).Result()
			probeCancel()
			if err == nil && value == expectedValue {
				cancel()
				return
			}
		}
	}
}

func releaseProbeLock(key, cancelKey, value string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := releaseProbeLockScript.Run(ctx, common.RDB, []string{key, cancelKey}, value).Err(); err != nil {
		common.SysLog(common.LogText("channel status probe lock cleanup failed: %v", err))
	}
}

// ValidateProbeToken checks the least-privilege requirements for a monitor
// token. It is exported so the administrator settings API can reject invalid
// tokens before persisting a target that could never run.
func ValidateProbeToken(token *model.Token, target Target) error {
	if token == nil || token.UserId <= 0 || token.Status != common.TokenStatusEnabled {
		return &ObservationError{Code: "PROBE_TOKEN_OWNER_INVALID", Message: "probe token must belong to an enabled non-admin user"}
	}
	if token.ExpiredTime != -1 && token.ExpiredTime <= common.GetTimestamp() {
		return &ObservationError{Code: "PROBE_TOKEN_EXPIRED", Message: "probe token is expired"}
	}
	if token.UnlimitedQuota || token.RemainQuota <= 0 {
		return &ObservationError{Code: "PROBE_TOKEN_QUOTA_INVALID", Message: "probe token must have a finite positive quota"}
	}
	if token.Group != target.Group {
		return &ObservationError{Code: "PROBE_TOKEN_GROUP_INVALID", Message: "probe token must be fixed to its target group"}
	}
	if !token.ModelLimitsEnabled || !token.GetModelLimitsMap()[target.Model] {
		return &ObservationError{Code: "PROBE_TOKEN_MODEL_INVALID", Message: "probe token must be limited to its target model"}
	}
	if token.AllowIps == nil || len(token.GetIpLimits()) != 1 {
		return &ObservationError{Code: "PROBE_TOKEN_IP_INVALID", Message: "probe token must be restricted to loopback only"}
	}
	allowedIP := strings.TrimSpace(token.GetIpLimits()[0])
	if allowedIP != "127.0.0.1" && allowedIP != "127.0.0.1/32" {
		return &ObservationError{Code: "PROBE_TOKEN_IP_INVALID", Message: "probe token must be restricted to loopback only"}
	}
	user, err := model.GetUserById(token.UserId, false)
	if err != nil || user == nil || user.Status != common.UserStatusEnabled {
		return &ObservationError{Code: "PROBE_TOKEN_USER_UNAVAILABLE", Message: "probe token user is unavailable"}
	}
	if user.Role >= common.RoleAdminUser {
		return &ObservationError{Code: "PROBE_TOKEN_OWNER_INVALID", Message: "probe token must belong to an enabled non-admin user"}
	}
	if !service.IsUserSelectableGroup(user.Group, target.Group) {
		return &ObservationError{Code: "PROBE_TOKEN_GROUP_FORBIDDEN", Message: "probe token user cannot use the target group"}
	}
	return nil
}
