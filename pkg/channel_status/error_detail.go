package channelstatus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

// ObservationError is visible to users of the monitored group. Its code and
// message come from gateway-defined diagnostics, never from upstream text.
type ObservationError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	StatusCode int    `json:"status_code,omitempty"`
}

func (failure *ObservationError) Error() string {
	if failure.StatusCode != 0 {
		return fmt.Sprintf("HTTP %d: %s", failure.StatusCode, failure.Message)
	}
	return failure.Message
}

func recognizedError(statusCode int, values ...string) *ObservationError {
	for _, value := range values {
		if len(value) > 128 {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "invalid_api_key", "api_key_invalid", "channel:invalid_key", "invalid api key", "invalid api key.":
			return &ObservationError{Code: "INVALID_API_KEY", Message: "Invalid API key", StatusCode: statusCode}
		case "api_key_expired":
			return &ObservationError{Code: "API_KEY_EXPIRED", Message: "API key expired", StatusCode: statusCode}
		case "authentication_error", "invalid_authentication", "unauthenticated":
			return &ObservationError{Code: "AUTHENTICATION_ERROR", Message: "Authentication failed", StatusCode: statusCode}
		case "permission_denied", "permission_error", "access_denied":
			return &ObservationError{Code: "PERMISSION_DENIED", Message: "Permission denied", StatusCode: statusCode}
		case "rate_limit_error", "rate_limit_exceeded":
			return &ObservationError{Code: "RATE_LIMIT_EXCEEDED", Message: "Rate limit exceeded", StatusCode: statusCode}
		case "insufficient_quota", "quota_exceeded", "resource_exhausted":
			return &ObservationError{Code: "QUOTA_EXCEEDED", Message: "Quota exceeded", StatusCode: statusCode}
		case "model_not_found":
			return &ObservationError{Code: "MODEL_NOT_FOUND", Message: "Model not found", StatusCode: statusCode}
		case "overloaded_error":
			return &ObservationError{Code: "UPSTREAM_OVERLOADED", Message: "Upstream is overloaded", StatusCode: statusCode}
		case "service_unavailable":
			return &ObservationError{Code: "SERVICE_UNAVAILABLE", Message: "Service unavailable", StatusCode: statusCode}
		case "server_error", "internal_error":
			return &ObservationError{Code: "UPSTREAM_ERROR", Message: "Upstream returned an internal error", StatusCode: statusCode}
		case "channel:no_available_key":
			return &ObservationError{Code: "NO_AVAILABLE_API_KEY", Message: "No API key is available for the channel", StatusCode: statusCode}
		case "do_request_failed":
			return &ObservationError{Code: "UPSTREAM_REQUEST_FAILED", Message: "Upstream request failed", StatusCode: statusCode}
		case "channel:response_time_exceeded":
			return &ObservationError{Code: "RESPONSE_TIMEOUT", Message: "Request timed out", StatusCode: statusCode}
		}
	}
	return nil
}

func recognizedResponseError(payload gjson.Result, statusCode int) *ObservationError {
	// Prefer specific codes and exact known messages to broad provider types.
	return recognizedError(statusCode,
		payload.Get("error.code").String(), payload.Get("response.error.code").String(), payload.Get("code").String(),
		payload.Get("error.message").String(), payload.Get("response.error.message").String(), payload.Get("message").String(),
		payload.Get("error.type").String(), payload.Get("response.error.type").String(), payload.Get("type").String(),
	)
}

func probeHTTPError(body io.Reader, statusCode int) *ObservationError {
	const maxErrorBytes = 16 * 1024
	payload, err := io.ReadAll(io.LimitReader(body, maxErrorBytes+1))
	if err == nil && len(payload) <= maxErrorBytes && gjson.ValidBytes(payload) {
		if detail := recognizedResponseError(gjson.ParseBytes(payload), statusCode); detail != nil {
			return detail
		}
	}
	message := http.StatusText(statusCode)
	if message == "" {
		message = "Unexpected HTTP response"
	}
	return &ObservationError{Code: "PROBE_HTTP_ERROR", Message: message, StatusCode: statusCode}
}

func probeStreamFailure(data, code, message string) *ObservationError {
	if detail := recognizedResponseError(gjson.Parse(data), 0); detail != nil {
		return detail
	}
	return &ObservationError{Code: code, Message: message}
}

func relayFailureDetail(info *relaycommon.RelayInfo, apiErr *types.NewAPIError) *ObservationError {
	stream := info.StreamStatus.OutcomeSnapshot()
	if stream.Response == relaycommon.ResponseOutcomeFailed {
		statusCode := failureStatusCode(stream.ErrorStatus)
		if detail := recognizedError(statusCode, stream.ErrorCode, stream.ErrorType); detail != nil {
			return detail
		}
		return &ObservationError{Code: "STREAM_RESPONSE_FAILED", Message: "Stream reported a failed response", StatusCode: statusCode}
	}
	if apiErr != nil {
		for {
			var inner *types.NewAPIError
			if !errors.As(apiErr.Unwrap(), &inner) || inner == apiErr {
				break
			}
			apiErr = inner
		}
		statusCode := failureStatusCode(apiErr.StatusCode)
		var kind, message string
		switch payload := apiErr.RelayError.(type) {
		case types.OpenAIError:
			kind, message = payload.Type, payload.Message
		case types.ClaudeError:
			kind, message = payload.Type, payload.Message
		}
		if errors.Is(apiErr, context.DeadlineExceeded) {
			return &ObservationError{Code: "RESPONSE_TIMEOUT", Message: "Request timed out", StatusCode: statusCode}
		}
		if detail := recognizedError(statusCode, string(apiErr.GetErrorCode()), message, kind); detail != nil {
			return detail
		}
		if message := http.StatusText(statusCode); message != "" {
			return &ObservationError{Code: "REQUEST_FAILED", Message: message, StatusCode: statusCode}
		}
		return &ObservationError{Code: "REQUEST_FAILED", Message: "Request failed", StatusCode: statusCode}
	}
	if stream.EndReason == relaycommon.StreamEndReasonTimeout || info.StreamStatus != nil && errors.Is(info.StreamStatus.EndError, context.DeadlineExceeded) {
		return &ObservationError{Code: "STREAM_TIMEOUT", Message: "Stream timed out"}
	}
	if stream.Response == relaycommon.ResponseOutcomeIncomplete {
		return &ObservationError{Code: "STREAM_INCOMPLETE", Message: "Stream response was incomplete"}
	}
	if stream.EndReason == relaycommon.StreamEndReasonScannerErr {
		return &ObservationError{Code: "STREAM_READ_FAILED", Message: "Stream could not be read"}
	}
	if stream.ExpectsTerminal && stream.Response == relaycommon.ResponseOutcomeUnknown && stream.EndReason != relaycommon.StreamEndReasonDone && !stream.HasErrors {
		return &ObservationError{Code: "STREAM_MISSING_TERMINAL", Message: "Stream ended without a valid terminal event"}
	}
	return &ObservationError{Code: "STREAM_FAILED", Message: "Stream failed"}
}

func failureStatusCode(code int) int {
	if code >= 400 && code <= 599 {
		return code
	}
	return 0
}
