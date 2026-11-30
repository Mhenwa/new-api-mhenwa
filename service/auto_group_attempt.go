package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const autoGroupAttemptContextKey = "auto_group_attempt"

// AutoGroupAttempt owns one synchronous attempt. Its timer cancels the actual
// transport; the caller waits for that handler to exit before selecting again.
type AutoGroupAttempt struct {
	mu        sync.Mutex
	c         *gin.Context
	request   *http.Request
	writer    gin.ResponseWriter
	cancel    context.CancelFunc
	timer     *time.Timer
	committed bool
	responded bool
	started   bool
	failure   *types.NewAPIError
}

func AutoGroupAttemptFromContext(c *gin.Context) *AutoGroupAttempt {
	value, _ := c.Get(autoGroupAttemptContextKey)
	attempt, _ := value.(*AutoGroupAttempt)
	return attempt
}

func BeginAutoGroupAttempt(c *gin.Context, timeout time.Duration) *AutoGroupAttempt {
	ctx, cancel := context.WithCancel(c.Request.Context())
	attempt := &AutoGroupAttempt{c: c, request: c.Request, writer: c.Writer, cancel: cancel}
	c.Request = c.Request.WithContext(ctx)
	c.Set(autoGroupAttemptContextKey, attempt)
	c.Writer = &autoGroupResponseWriter{ResponseWriter: c.Writer, attempt: attempt, headers: c.Writer.Header().Clone()}
	attempt.timer = time.AfterFunc(timeout, func() {
		attempt.mu.Lock()
		defer attempt.mu.Unlock()
		if !attempt.committed && !attempt.responded && attempt.failure == nil {
			attempt.failure = types.NewErrorWithStatusCode(errors.New("Upstream first response time exceeded the configured limit"), types.ErrorCodeChannelResponseTimeExceeded, http.StatusGatewayTimeout)
			cancel()
		}
	})
	return attempt
}

func (a *AutoGroupAttempt) MarkUpstreamStarted() {
	a.mu.Lock()
	a.started = true
	a.mu.Unlock()
}

func (a *AutoGroupAttempt) Started() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.started
}

func (a *AutoGroupAttempt) Committed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.committed
}

func (a *AutoGroupAttempt) Responded() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.responded
}

func (a *AutoGroupAttempt) markResponseReady() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failure == nil {
		a.responded = true
		a.timer.Stop()
	}
}

func (a *AutoGroupAttempt) commit() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failure != nil {
		return a.failure
	}
	if err := a.request.Context().Err(); err != nil {
		return err
	}
	a.committed = true
	a.timer.Stop()
	return nil
}

func (a *AutoGroupAttempt) fail(message string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.committed || a.responded || a.failure != nil {
		return
	}
	a.failure = types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeBadResponse, http.StatusBadGateway)
	a.timer.Stop()
	a.cancel()
}

// ResponseError runs before settlement, including adaptors that return nil
// after an interrupted scanner. No cancelled control-only attempt is charged.
func (a *AutoGroupAttempt) ResponseError(info *relaycommon.RelayInfo) *types.NewAPIError {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failure != nil {
		return a.failure
	}
	if !a.committed && !a.responded && info != nil && info.StreamStatus != nil {
		return types.NewErrorWithStatusCode(errors.New("Upstream stream ended before a successful response"), types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	return nil
}

func AutoGroupResponseError(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) *types.NewAPIError {
	if attempt := AutoGroupAttemptFromContext(c); attempt != nil {
		if apiErr == nil && info.StreamStatus == nil {
			attempt.markResponseReady()
		}
		return attempt.ResponseError(info)
	}
	return nil
}

// ObserveAutoGroupStreamEvent stops the first-response timer before a reply
// plugin can hold back output. Upstream generation is then a no-replay barrier,
// even when the plugin has not yet released its checked text to the client.
func ObserveAutoGroupStreamEvent(c *gin.Context, payload string) {
	attempt := AutoGroupAttemptFromContext(c)
	if attempt == nil {
		return
	}
	business, failure := autoGroupStreamResponse(payload)
	if failure != "" {
		attempt.fail(failure)
		return
	}
	if business {
		attempt.markResponseReady()
	}
}

func autoGroupStreamResponse(payload string) (bool, string) {
	if payload == "[DONE]" {
		return true, ""
	}
	if !ojson.Valid(payload) {
		return false, ""
	}
	kind := ojson.Get(payload, "type").String()
	errorValue := ojson.Get(payload, "error")
	failed := errorValue.Exists() && errorValue.Type != ojson.Null ||
		kind == "error" || kind == "response.failed" || kind == "response.error" ||
		kind == "response.cancelled" || kind == "response.canceled" || kind == "response.incomplete" ||
		ojson.Get(payload, "response.status").String() == "failed"
	if failed {
		for _, path := range []string{"response.usage.input_tokens", "response.usage.output_tokens", "response.usage.total_tokens", "usage.prompt_tokens", "usage.completion_tokens", "usage.total_tokens"} {
			if ojson.Get(payload, path).Int() > 0 {
				return true, ""
			}
		}
		message := ojson.Get(payload, "response.error.message").String()
		if message == "" {
			message = ojson.Get(payload, "error.message").String()
		}
		if message == "" {
			message = "Upstream returned a failed response"
		}
		return false, message
	}
	switch kind {
	case "ping", "response.created", "response.queued", "response.in_progress", "message_start":
		return false, ""
	case "content_block_start":
		block := ojson.Get(payload, "content_block")
		if block.Get("type").String() == "text" && block.Get("text").String() == "" {
			return false, ""
		}
		if block.Get("type").String() == "thinking" && block.Get("thinking").String() == "" {
			return false, ""
		}
	case "response.output_item.added":
		item := ojson.Get(payload, "item")
		if item.Get("type").String() == "message" && len(item.Get("content").Array()) == 0 || item.Get("type").String() == "reasoning" && len(item.Get("summary").Array()) == 0 {
			return false, ""
		}
	case "response.content_part.added", "response.reasoning_summary_part.added":
		if ojson.Get(payload, "part.text").String() == "" {
			return false, ""
		}
	case "response.output_text.delta", "response.function_call_arguments.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.refusal.delta":
		return ojson.Get(payload, "delta").String() != "", ""
	case "content_block_delta":
		delta := ojson.Get(payload, "delta")
		return delta.Get("text").String() != "" || delta.Get("thinking").String() != "" || delta.Get("partial_json").String() != "" || delta.Get("signature").String() != "", ""
	case "":
		choices := ojson.Get(payload, "choices")
		if choices.IsArray() {
			for _, choice := range choices.Array() {
				delta := choice.Get("delta")
				content := delta.Get("content")
				if choice.Get("finish_reason").String() != "" || content.Type == ojson.String && content.String() != "" ||
					content.IsArray() && len(content.Array()) > 0 || delta.Get("reasoning_content").String() != "" || delta.Get("reasoning").String() != "" || delta.Get("refusal").String() != "" || len(delta.Get("tool_calls").Array()) > 0 ||
					delta.Get("function_call.name").String() != "" || delta.Get("function_call.arguments").String() != "" || delta.Get("audio.data").String() != "" {
					return true, ""
				}
			}
			return false, ""
		}
	}
	return true, ""
}

func (a *AutoGroupAttempt) Finish() {
	a.mu.Lock()
	a.timer.Stop()
	a.cancel()
	a.mu.Unlock()
	a.c.Request, a.c.Writer = a.request, a.writer
	a.c.Set(autoGroupAttemptContextKey, nil)
}

// Initial lifecycle events remain private until real output (or a successful
// empty completion). This lets a timeout discard response IDs from failed
// attempts. SSE comments still pass through as connection keepalive.
type autoGroupResponseWriter struct {
	gin.ResponseWriter
	attempt *AutoGroupAttempt
	mu      sync.Mutex
	pending bytes.Buffer
	line    bytes.Buffer
	status  int
	headers http.Header
}

func (w *autoGroupResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *autoGroupResponseWriter) Header() http.Header {
	if w.attempt.Committed() {
		return w.ResponseWriter.Header()
	}
	return w.headers
}

// Only local SSE keepalive headers may escape a discarded attempt. Provider
// headers, lengths and encodings are published together with committed output.
func (w *autoGroupResponseWriter) publishHeaders(keepAlive bool) {
	if w.ResponseWriter.Written() {
		return
	}
	header := w.ResponseWriter.Header()
	if keepAlive {
		for _, name := range []string{"Content-Type", "Cache-Control", "Connection", "Transfer-Encoding", "X-Accel-Buffering"} {
			if value := w.headers.Get(name); value != "" {
				header.Set(name, value)
			}
		}
		return
	}
	clear(header)
	for key, values := range w.headers {
		header[key] = append([]string(nil), values...)
	}
}
func (w *autoGroupResponseWriter) WriteHeader(status int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.attempt.Committed() {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if status >= 100 {
		w.status = status
	}
}
func (w *autoGroupResponseWriter) WriteHeaderNow() {
	if w.attempt.Committed() {
		w.ResponseWriter.WriteHeaderNow()
	}
}
func (w *autoGroupResponseWriter) WriteString(data string) (int, error) { return w.Write([]byte(data)) }
func (w *autoGroupResponseWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.attempt.ResponseError(nil); err != nil {
		return 0, err
	}
	if w.attempt.Committed() {
		return w.ResponseWriter.Write(data)
	}
	stream := strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream")
	if stream && bytes.HasPrefix(bytes.TrimSpace(data), []byte(":")) && !bytes.Contains(data, []byte("data:")) {
		w.ResponseWriter.WriteHeader(http.StatusOK)
		w.publishHeaders(true)
		return w.ResponseWriter.Write(data)
	}
	if stream {
		w.pending.Write(data)
		w.line.Write(data)
		business := false
		for {
			buffer := w.line.Bytes()
			end := bytes.IndexByte(buffer, '\n')
			if end < 0 {
				break
			}
			line := strings.TrimSpace(string(buffer[:end]))
			w.line.Next(end + 1)
			payload, ok := strings.CutPrefix(line, "data:")
			if !ok {
				continue
			}
			payload = strings.TrimSpace(payload)
			if payload == "" {
				continue
			}
			ready, failure := autoGroupStreamResponse(payload)
			if failure != "" && !w.attempt.Responded() {
				w.attempt.fail(failure)
				return len(data), nil
			}
			business = business || ready || failure != ""
		}
		if !business {
			if w.pending.Len() > 256<<10 {
				w.attempt.fail("Upstream sent too much stream metadata before its first response")
				return 0, w.attempt.ResponseError(nil)
			}
			return len(data), nil
		}
	}
	if err := w.attempt.commit(); err != nil {
		return 0, err
	}
	if w.status != 0 {
		w.ResponseWriter.WriteHeader(w.status)
	} else {
		w.ResponseWriter.WriteHeader(http.StatusOK)
	}
	w.publishHeaders(false)
	if stream {
		_, err := w.ResponseWriter.Write(w.pending.Bytes())
		w.pending.Reset()
		return len(data), err
	}
	return w.ResponseWriter.Write(data)
}
func (w *autoGroupResponseWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.attempt.Committed() || w.ResponseWriter.Written() {
		w.ResponseWriter.Flush()
	}
}

var _ io.StringWriter = (*autoGroupResponseWriter)(nil)

// DecideAutoGroupRetry deliberately ignores the legacy status-code retry list:
// this mode exhausts its explicit ordered policy, while keeping replay barriers.
func DecideAutoGroupRetry(c *gin.Context, info *relaycommon.RelayInfo, attempt *AutoGroupAttempt, err *types.NewAPIError) PolicyDecision {
	stop := func(reason string) PolicyDecision {
		return PolicyDecision{Action: "stop", Reason: reason, Source: "auto_group"}
	}
	if c.Request.Context().Err() != nil {
		return stop("client_cancelled")
	}
	if GetChannelConstraints(c).SuppressesRetry() {
		return stop("pinned_channel")
	}
	if types.IsSkipRetryError(err) {
		return stop("non_retryable_error")
	}
	if attempt == nil || !attempt.Started() {
		return stop("local_request_error")
	}
	if attempt.Committed() || attempt.Responded() {
		return stop("response_started")
	}
	if billing, ok := info.Billing.(interface{ IsFinalized() bool }); ok && billing.IsFinalized() {
		return stop("billing_finalized")
	}
	if err == nil {
		return stop("request_completed")
	}
	return PolicyDecision{Action: "retry", Reason: "next_auto_group", Source: "auto_group"}
}

// These adaptors create durable jobs, run workflows, or own SDK/socket loops
// without the common HTTP attempt lifecycle. Automatic keys fail closed before
// submitting them; fixed-group keys keep the existing provider behavior.
func AutoGroupChannelSupportsReplay(channelType int) bool {
	switch channelType {
	case constant.ChannelTypeCoze, constant.ChannelTypeReplicate, constant.ChannelTypeDify,
		constant.ChannelTypeXunfei, constant.ChannelTypeAws, constant.ChannelTypeTaskPlugin:
		return false
	default:
		return true
	}
}
