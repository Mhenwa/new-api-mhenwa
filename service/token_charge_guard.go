package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const chargeGuardErrorKey = "token_charge_guard_error"

type chargeGuardFailureOutcome struct {
	ready           chan struct{}
	additionalQuota int
}

// BeginTokenChargeGuardFailureFinalization shares the final additional fee
// with an already-running refund without reading a recycled Gin context.
func BeginTokenChargeGuardFailureFinalization(c *gin.Context) func() {
	if c == nil {
		return func() {}
	}
	outcome := &chargeGuardFailureOutcome{ready: make(chan struct{})}
	c.Set("token_charge_guard_failure_outcome", outcome)
	return func() { close(outcome.ready) }
}

func recordTokenChargeGuardAdditionalFee(c *gin.Context, quota int) {
	value, _ := c.Get("token_charge_guard_failure_outcome")
	if outcome, ok := value.(*chargeGuardFailureOutcome); ok {
		outcome.additionalQuota += quota
	}
}

func tokenChargeGuardFinalAmount(c *gin.Context, base int) int {
	value, _ := c.Get("token_charge_guard_failure_outcome")
	if outcome, ok := value.(*chargeGuardFailureOutcome); ok {
		<-outcome.ready
		return common.QuotaFromFloat(float64(base) + float64(outcome.additionalQuota))
	}
	return base
}

func newTokenChargeGuardError() *types.NewAPIError {
	return types.NewErrorWithStatusCode(model.ErrTokenChargeGuard, types.ErrorCode("abnormal_charge_detected"), http.StatusForbidden,
		types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
}

// TokenChargeGuardError is a local rejection after successful settlement. It
// must not be mistaken for a billing failure, refunded, or retried upstream.
func TokenChargeGuardError(c *gin.Context) *types.NewAPIError {
	if c == nil {
		return nil
	}
	value, _ := c.Get(chargeGuardErrorKey)
	apiError, _ := value.(*types.NewAPIError)
	return apiError
}

// RecordTokenChargeGuard observes an absolute final amount, not a reservation
// or billing delta. Epochs prevent a completion predating a manual reset from
// disabling a key that its owner has just re-enabled.
func RecordTokenChargeGuard(c *gin.Context, info *relaycommon.RelayInfo, actualQuota int) *types.NewAPIError {
	if c == nil || info == nil || info.TokenId <= 0 || info.IsPlayground || info.IsChannelTest {
		return nil
	}
	value, exists := c.Get("token_charge_guard_epoch")
	epoch, valid := value.(int64)
	if !exists || !valid {
		return nil
	}
	requestID := tokenChargeGuardRequestID(c, info)
	cacheHitRate := tokenChargeGuardCacheHitRate(c)
	tripped, err := model.RecordTokenCharge(info.TokenId, epoch, requestID, actualQuota, cacheHitRate)
	if err != nil {
		logger.LogError(c, common.LogText("failed to persist charge monitoring for token %d", info.TokenId))
		apiError := newTokenChargeGuardUnavailableError()
		c.Set(chargeGuardErrorKey, apiError)
		return apiError
	}
	c.Set("token_charge_guard_recorded", true)
	if tripped {
		apiError := newTokenChargeGuardError()
		c.Set(chargeGuardErrorKey, apiError)
		return apiError
	}
	return nil
}

func newTokenChargeGuardUnavailableError() *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("Charge monitoring is temporarily unavailable. Please try again later. 异常扣费监测暂时不可用，请稍后重试"),
		types.ErrorCode("charge_monitor_unavailable"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
}

// CheckTokenChargeGuard checks an existing task's outcome without recording its
// old request identity again after it may have left the rolling window.
func CheckTokenChargeGuard(c *gin.Context, tokenID int, epoch int64) *types.NewAPIError {
	if c == nil || tokenID <= 0 {
		return nil
	}
	snapshot, err := model.GetTokenChargeGuard(tokenID)
	if err != nil {
		apiError := newTokenChargeGuardUnavailableError()
		c.Set(chargeGuardErrorKey, apiError)
		return apiError
	}
	if snapshot.Epoch == epoch && snapshot.Tripped {
		apiError := newTokenChargeGuardError()
		c.Set(chargeGuardErrorKey, apiError)
		return apiError
	}
	return nil
}

func tokenChargeGuardRequestID(c *gin.Context, info *relaycommon.RelayInfo) string {
	requestID := info.RequestId
	if requestID == "" {
		requestID = c.GetString(common.RequestIdKey)
	}
	if requestID == "" {
		// Internal callers normally supply RequestId; reuse one generated ID
		// across repeated settlement callbacks for the same request.
		requestID = c.GetString("token_charge_guard_request_id")
		if requestID == "" {
			requestID = common.GetUUID()
			c.Set("token_charge_guard_request_id", requestID)
		}
	}
	return requestID
}

// FinalizeUnsettledTokenChargeGuard accounts for a real completed upstream
// request even when no charge is due. Validation failures and retry attempts
// do not move the window. BillingSession owns asynchronous refund completion.
func FinalizeUnsettledTokenChargeGuard(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil || info.ForcePreConsume || info.RelayFormat == types.RelayFormatOpenAIRealtime ||
		!c.GetBool("token_charge_guard_upstream_attempted") || c.GetBool("token_charge_guard_disabled") {
		return
	}
	if c.GetBool("token_charge_guard_recorded") {
		if _, hasFeeFinalization := c.Get("token_charge_guard_failure_outcome"); !hasFeeFinalization {
			return
		}
	}
	if session, ok := info.Billing.(*BillingSession); ok {
		waitContext := context.Background()
		if c.Request != nil {
			waitContext = c.Request.Context()
		}
		waitContext, cancel := context.WithTimeout(waitContext, 15*time.Second)
		defer cancel()
		if amount, known := session.waitForCommittedCharge(waitContext); known {
			// The refund worker already finalized this logical request. Reuse
			// its outcome: a second append could resurrect it after concurrent
			// requests have evicted its identity from the rolling window.
			session.mu.Lock()
			recorded, guardError := session.refundGuardRecorded, session.refundGuardError
			session.mu.Unlock()
			if recorded {
				c.Set("token_charge_guard_recorded", true)
				if guardError != nil {
					c.Set(chargeGuardErrorKey, guardError)
				}
				return
			}
			RecordTokenChargeGuard(c, info, tokenChargeGuardFinalAmount(c, amount))
			return
		}
		session.mu.Lock()
		pending := session.refunded || session.needsRefundLocked()
		session.mu.Unlock()
		if pending {
			c.Set(chargeGuardErrorKey, newTokenChargeGuardUnavailableError())
			return
		}
	} else if info.Billing != nil {
		return
	}
	RecordTokenChargeGuard(c, info, tokenChargeGuardFinalAmount(c, 0))
}

// BeginTokenChargeGuardResponse lets the triggering request receive a useful
// error even when its charge becomes known only after the adaptor wrote its
// answer. Text deltas remain streaming; success terminators wait for settlement.
// Buffered responses and incomplete SSE events share a bounded private spool.
func BeginTokenChargeGuardResponse(c *gin.Context) func() {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost || c.GetBool("token_charge_guard_disabled") {
		return func() {}
	}
	if _, exists := c.Get("token_charge_guard_epoch"); !exists {
		return func() {}
	}
	original := c.Writer
	writer := &chargeGuardResponseWriter{ResponseWriter: original, headers: original.Header().Clone(), status: http.StatusOK}
	c.Writer = writer
	return func() {
		recovered := recover()
		// Keep the wrapper installed while finalizing; restore the exact
		// outer writer after inner stream/reply wrappers have finished.
		defer func() {
			c.Writer = original
			if recovered != nil {
				panic(recovered)
			}
		}()
		if recovered != nil {
			writer.abort()
			return
		}
		if c.Request.Context().Err() != nil {
			writer.mu.Lock()
			preserveTerminalFrame := writer.terminal && writer.ResponseWriter.Written()
			writer.mu.Unlock()
			if !preserveTerminalFrame {
				writer.abort()
				return
			}
		}
		if err := writer.finish(c, TokenChargeGuardError(c)); err != nil {
			logger.LogWarn(c, common.LogText("failed to deliver charge-monitored response"))
		}
	}
}

type chargeGuardResponseWriter struct {
	gin.ResponseWriter
	mu            sync.Mutex
	headers       http.Header
	status        int
	size          int
	written       bool
	finished      bool
	spool         chargeGuardSpool
	lineStart     int64
	eventTerminal bool
	failure       error
	terminal      bool
}

const chargeGuardMemoryLimit = 1 << 20

// chargeGuardSpool bounds aggregate memory, including a data line split over
// arbitrarily many writes. Spill files are private (0600), never fall back to
// unbounded memory, and are removed on every response exit path.
type chargeGuardSpool struct {
	memory []byte
	file   *os.File
	path   string
	size   int64
}

func (s *chargeGuardSpool) Write(data []byte) (int, error) {
	if s.file == nil && s.size+int64(len(data)) <= chargeGuardMemoryLimit {
		needed := len(s.memory) + len(data)
		if needed > cap(s.memory) {
			capacity := min(chargeGuardMemoryLimit, max(256, needed, 2*cap(s.memory)))
			buffer := make([]byte, len(s.memory), capacity)
			copy(buffer, s.memory)
			s.memory = buffer
		}
		s.memory = append(s.memory, data...)
		s.size += int64(len(data))
		return len(data), nil
	}
	if s.file == nil {
		path, file, err := common.CreateDiskCacheFile(common.DiskCacheTypeBody)
		if err != nil {
			return 0, err
		}
		s.path, s.file = path, file
		if _, err = file.Write(s.memory); err != nil {
			_ = s.Close()
			return 0, err
		}
		s.memory = nil
	}
	n, err := s.file.Write(data)
	s.size += int64(n)
	return n, err
}

func (s *chargeGuardSpool) ReadAt(data []byte, offset int64) (int, error) {
	if s.file != nil {
		return s.file.ReadAt(data, offset)
	}
	return bytes.NewReader(s.memory).ReadAt(data, offset)
}

func (s *chargeGuardSpool) copyTo(destination io.Writer) error {
	_, err := io.CopyBuffer(destination, io.NewSectionReader(s, 0, s.size), make([]byte, 32<<10))
	return err
}

func (s *chargeGuardSpool) Close() error {
	var err error
	if s.file != nil {
		err = s.file.Close()
		if removeErr := common.RemoveDiskCacheFile(s.path); removeErr != nil && !os.IsNotExist(removeErr) {
			err = errors.Join(err, removeErr)
		}
	}
	s.memory, s.file, s.path, s.size = nil, nil, "", 0
	return err
}

func (w *chargeGuardResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *chargeGuardResponseWriter) Header() http.Header         { return w.headers }
func (w *chargeGuardResponseWriter) Status() int                 { return w.status }
func (w *chargeGuardResponseWriter) Size() int {
	if !w.written {
		return -1
	}
	return w.size
}
func (w *chargeGuardResponseWriter) Written() bool { return w.written || w.ResponseWriter.Written() }
func (w *chargeGuardResponseWriter) WriteHeader(status int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.written && status >= 100 {
		w.status = status
	}
}
func (w *chargeGuardResponseWriter) WriteHeaderNow() {
	// Defer committing a non-stream status along with its body. SSE Flush
	// still commits connection keepalive without waiting for a full answer.
}
func (w *chargeGuardResponseWriter) publishHeaders() {
	if w.ResponseWriter.Written() {
		return
	}
	clear(w.ResponseWriter.Header())
	for name, values := range w.headers {
		w.ResponseWriter.Header()[name] = append([]string(nil), values...)
	}
	w.ResponseWriter.WriteHeader(w.status)
}
func (w *chargeGuardResponseWriter) store(data []byte) error {
	_, err := w.spool.Write(data)
	return err
}
func (w *chargeGuardResponseWriter) WriteString(data string) (int, error) {
	written := 0
	for len(data) > 0 {
		end := min(len(data), 32<<10)
		n, err := w.Write([]byte(data[:end]))
		written += n
		if err != nil {
			return written, err
		}
		data = data[end:]
	}
	return written, nil
}
func (w *chargeGuardResponseWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finished {
		return 0, io.ErrClosedPipe
	}
	if w.failure != nil {
		return 0, w.failure
	}
	defer func() {
		if w.failure != nil {
			_ = w.spool.Close()
		}
	}()
	w.written = true
	w.size += len(data)
	if !strings.HasPrefix(w.headers.Get("Content-Type"), "text/event-stream") {
		w.failure = w.store(data)
		return len(data), w.failure
	}
	if w.terminal {
		w.failure = w.store(data)
		return len(data), w.failure
	}
	for remaining := data; len(remaining) > 0; {
		newline := bytes.IndexByte(remaining, '\n')
		end := len(remaining)
		if newline >= 0 {
			end = newline + 1
		}
		if w.failure = w.store(remaining[:end]); w.failure != nil {
			return 0, w.failure
		}
		remaining = remaining[end:]
		if newline < 0 {
			break
		}
		lineEnd := w.spool.size - 1
		if lineEnd > w.lineStart {
			var last [1]byte
			if _, w.failure = w.spool.ReadAt(last[:], lineEnd-1); w.failure != nil {
				return 0, w.failure
			}
			if last[0] == '\r' {
				lineEnd--
			}
		}
		if lineEnd > w.lineStart {
			var terminal bool
			terminal, w.failure = chargeGuardTerminalLine(&w.spool, w.lineStart, lineEnd-w.lineStart)
			if w.failure != nil {
				return 0, w.failure
			}
			w.eventTerminal = w.eventTerminal || terminal
			w.lineStart = w.spool.size
			continue
		}
		if w.eventTerminal {
			w.terminal = true
			w.failure = w.store(remaining)
			return len(data), w.failure
		}
		w.publishHeaders()
		if w.failure = w.spool.copyTo(w.ResponseWriter); w.failure != nil {
			return 0, w.failure
		}
		if w.failure = w.spool.Close(); w.failure != nil {
			return 0, w.failure
		}
		w.lineStart = 0
	}
	return len(data), nil
}
func (w *chargeGuardResponseWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if strings.HasPrefix(w.headers.Get("Content-Type"), "text/event-stream") {
		w.publishHeaders()
		w.ResponseWriter.Flush()
	}
}

func chargeGuardTerminalLine(source io.ReaderAt, offset, size int64) (bool, error) {
	reader := bufio.NewReaderSize(io.NewSectionReader(source, offset, size), 256)
	for {
		b, err := reader.Peek(1)
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if b[0] != ' ' && b[0] != '\t' {
			break
		}
		_, _ = reader.Discard(1)
		offset++
		size--
	}
	var prefix [5]byte
	if _, err := io.ReadFull(reader, prefix[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		return false, err
	}
	if string(prefix[:]) != "data:" {
		return false, nil
	}
	offset += 5
	size -= 5
	for {
		b, err := reader.Peek(1)
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if b[0] != ' ' && b[0] != '\t' {
			break
		}
		_, _ = reader.Discard(1)
		offset++
		size--
	}
	if size <= 64 {
		payload, err := io.ReadAll(io.NewSectionReader(source, offset, size))
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(string(payload)) == "[DONE]" {
			return true, nil
		}
	}
	section := io.NewSectionReader(source, offset, size)
	if size > chargeGuardMemoryLimit {
		// ReaderAt falls back to a whole-body allocation for malformed JSON;
		// validate through a fixed window before examining giant image frames.
		if err := chargeGuardBoundMetadata(section); err != nil {
			return false, err
		}
		_, _ = section.Seek(0, io.SeekStart)
		valid, err := ojson.ValidReader(section)
		if err != nil || !valid {
			return false, err
		}
	}
	paths := []string{"type", "delta.stop_reason", "choices.0.finish_reason", "candidates.0.finishReason"}
	if size > chargeGuardMemoryLimit {
		// Model APIs bound their requested alternatives; explicit indexes keep
		// ReaderAt from materializing entire multimodal candidate arrays.
		for index := 1; index < 128; index++ {
			paths = append(paths, fmt.Sprintf("choices.%d.finish_reason", index), fmt.Sprintf("candidates.%d.finishReason", index))
		}
	}
	metadata, err := ojson.GetManyReaderAt(section, size, paths...)
	if err != nil {
		return false, err
	}
	switch metadata[0].String() {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "message_stop", "image_generation.completed", "image_edit.completed":
		return true, nil
	}
	for _, value := range metadata[1:] {
		if value.String() != "" {
			return true, nil
		}
	}
	if metadata[0].String() != "" {
		return false, nil
	}
	// Normal multi-choice streams are small enough to examine every item.
	// Never ask ReaderAt for an array or wildcard: that would copy image data.
	if size <= chargeGuardMemoryLimit {
		payload, err := io.ReadAll(section)
		if err != nil {
			return false, err
		}
		for _, choice := range ojson.GetBytesNoCopy(payload, "choices").Array() {
			if choice.Get("finish_reason").String() != "" {
				return true, nil
			}
		}
		for _, candidate := range ojson.GetBytesNoCopy(payload, "candidates").Array() {
			if candidate.Get("finishReason").String() != "" {
				return true, nil
			}
		}
	}
	return false, nil
}

// Bound selected scalar values and JSON nesting before ReaderAt inspection.
// Long image/content strings are skipped; a provider cannot force a whole-file
// allocation by putting image data in a metadata field or an oversized number.
func chargeGuardBoundMetadata(source io.Reader) error {
	reader := bufio.NewReaderSize(source, 32<<10)
	metadata, depth, numberLength := false, 0, 0
	invalid := errors.New("charge-monitored stream metadata exceeds its limits")
	for {
		value, err := reader.ReadByte()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if value == ' ' || value == '\t' || value == '\r' || value == '\n' {
			numberLength = 0
			continue
		}
		if value == '"' {
			var token [256]byte
			token[0] = '"'
			length, escaped := 1, false
			for {
				b, err := reader.ReadByte()
				if err != nil {
					return invalid
				}
				if length < len(token) {
					token[length] = b
				}
				length++
				if b == '"' && !escaped {
					break
				}
				if b == '\\' && !escaped {
					escaped = true
				} else {
					escaped = false
				}
			}
			if metadata && length > len(token) {
				return invalid
			}
			metadata = false
			for {
				b, err := reader.ReadByte()
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
				if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
					continue
				}
				if b == ':' && length <= len(token) {
					switch ojson.Parse(string(token[:length])).String() {
					case "type", "stop_reason", "finish_reason", "finishReason":
						metadata = true
					}
				} else {
					_ = reader.UnreadByte()
				}
				break
			}
			numberLength = 0
			continue
		}
		if metadata {
			if value != 'n' {
				return invalid
			}
			metadata = false
		}
		switch value {
		case '{', '[':
			depth++
			if depth > 128 {
				return invalid
			}
		case '}', ']':
			depth--
		}
		if value == '-' || value == '+' || value == '.' || value == 'e' || value == 'E' || value >= '0' && value <= '9' {
			numberLength++
			if numberLength > 256 {
				return invalid
			}
		} else {
			numberLength = 0
		}
	}
}

func (w *chargeGuardResponseWriter) abort() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.finished = true
	_ = w.spool.Close()
}

func (w *chargeGuardResponseWriter) finish(c *gin.Context, apiError *types.NewAPIError) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finished {
		return nil
	}
	w.finished = true
	defer func() { _ = w.spool.Close() }()
	if w.failure != nil && apiError == nil {
		apiError = types.NewErrorWithStatusCode(errors.New("Charge monitoring response buffering failed. Please try again later. 异常扣费监测响应缓存失败，请稍后重试"),
			types.ErrorCode("charge_monitor_unavailable"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	if apiError != nil {
		return w.writeError(c, apiError)
	}
	w.publishHeaders()
	return w.spool.copyTo(w.ResponseWriter)
}

func (w *chargeGuardResponseWriter) writeError(c *gin.Context, apiError *types.NewAPIError) error {
	path := c.Request.URL.Path
	claude := strings.HasSuffix(path, "/messages")
	stream := strings.HasPrefix(w.headers.Get("Content-Type"), "text/event-stream") && w.ResponseWriter.Written()
	if !stream {
		w.status = apiError.StatusCode
		w.headers.Del("Content-Length")
		w.headers.Del("Content-Encoding")
		w.headers.Set("Content-Type", "application/json; charset=utf-8")
	}
	var payload any = gin.H{"error": apiError.ToOpenAIError()}
	if claude {
		payload = gin.H{"type": "error", "error": apiError.ToClaudeError()}
	} else if stream && strings.HasSuffix(path, "/responses") {
		payload = gin.H{"type": "error", "code": apiError.GetErrorCode(), "message": apiError.Error()}
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	w.publishHeaders()
	if !stream {
		_, err = w.ResponseWriter.Write(body)
		return err
	}
	if claude || strings.HasSuffix(path, "/responses") {
		_, err = io.WriteString(w.ResponseWriter, "event: error\ndata: "+string(body)+"\n\n")
	} else {
		_, err = io.WriteString(w.ResponseWriter, "data: "+string(body)+"\n\ndata: [DONE]\n\n")
	}
	w.ResponseWriter.Flush()
	return err
}
