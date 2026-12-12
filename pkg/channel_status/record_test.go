package channelstatus

import (
	"context"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesContentObservationRecordsToolInputAndCompletedOutput(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	for _, test := range []struct {
		name    string
		payload string
		content bool
	}{
		{"custom tool input delta", `{"type":"response.custom_tool_call_input.delta","delta":"*** Begin Patch"}`, true},
		{"empty custom tool delta", `{"type":"response.custom_tool_call_input.delta","delta":""}`, false},
		{"finished text", `{"type":"response.output_text.done","text":"OK"}`, true},
		{"finished reasoning", `{"type":"response.reasoning_summary_text.done","text":"Plan"}`, true},
		{"finished refusal", `{"type":"response.refusal.done","refusal":"Unable to comply"}`, true},
		{"finished function arguments", `{"type":"response.function_call_arguments.done","arguments":"{}"}`, true},
		{"finished custom tool input", `{"type":"response.custom_tool_call_input.done","input":"*** Begin Patch"}`, true},
		{"complete function item", `{"type":"response.output_item.added","item":{"type":"function_call","name":"run","arguments":"{}"}}`, true},
		{"complete custom tool item", `{"type":"response.output_item.done","item":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch"}}`, true},
		{"complete message item", `{"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"OK"}]}}`, true},
		{"complete reasoning item", `{"type":"response.output_item.done","item":{"type":"reasoning","summary":[{"type":"summary_text","text":"Plan"}]}}`, true},
		{"complete response output", `{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","arguments":"{}"}]}}`, true},
		{"complete response refusal", `{"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"refusal","refusal":"Unable to comply"}]}]}}`, true},
		{"empty tool item", `{"type":"response.output_item.added","item":{"type":"function_call","name":"run","arguments":""}}`, false},
		{"empty message item", `{"type":"response.output_item.added","item":{"type":"message","content":[]}}`, false},
		{"empty reasoning item", `{"type":"response.output_item.added","item":{"type":"reasoning","summary":[]}}`, false},
		{"created event", `{"type":"response.created","response":{"status":"in_progress"}}`, false},
		{"usage only terminal", `{"type":"response.completed","response":{"status":"completed","usage":{"output_tokens":20}}}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var window streamOutputWindow
			window.Observe([]byte(test.payload), base)
			first, last, frames := window.Snapshot()
			if test.content {
				assert.Equal(t, base, first)
				assert.Equal(t, base, last)
				assert.Equal(t, 1, frames)
			} else {
				assert.True(t, first.IsZero())
				assert.True(t, last.IsZero())
				assert.Zero(t, frames)
			}
			assert.Zero(t, observedOutputSpeed(&window, 20), "one output event cannot measure generation speed")
		})
	}
}

func TestResponsesOutputSnapshotsDoNotExtendGenerationWindow(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	for _, delta := range []bool{false, true} {
		t.Run(map[bool]string{false: "snapshot only", true: "after content deltas"}[delta], func(t *testing.T) {
			var window streamOutputWindow
			if delta {
				window.Observe([]byte(`{"type":"response.custom_tool_call_input.delta","delta":"first"}`), base)
				window.Observe([]byte(`{"type":"response.custom_tool_call_input.delta","delta":"last"}`), base.Add(time.Second))
			} else {
				window.Observe([]byte(`{"type":"response.output_item.added","item":{"type":"custom_tool_call","input":"all input"}}`), base)
			}
			first, last, frames := window.Snapshot()
			window.Observe([]byte(`{"type":"response.custom_tool_call_input.done","input":"all input"}`), base.Add(5*time.Second))
			window.Observe([]byte(`{"type":"response.output_item.done","item":{"type":"custom_tool_call","input":"all input"}}`), base.Add(6*time.Second))
			window.Observe([]byte(`{"type":"response.completed","response":{"output":[{"type":"custom_tool_call","input":"all input"}]}}`), base.Add(7*time.Second))
			gotFirst, gotLast, gotFrames := window.Snapshot()
			assert.Equal(t, first, gotFirst)
			assert.Equal(t, last, gotLast)
			assert.Equal(t, frames, gotFrames)
			if delta {
				assert.Equal(t, float64(20), observedOutputSpeed(&window, 20))
			} else {
				assert.Zero(t, observedOutputSpeed(&window, 20))
			}
		})
	}
}

func TestRealToolCallRecordsFirstContentInGroupHistory(t *testing.T) {
	for _, payload := range []string{
		`{"type":"response.custom_tool_call_input.delta","delta":"*** Begin Patch"}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","arguments":"{}"}}`,
	} {
		t.Run(payload, func(t *testing.T) {
			setupChannelStatusStore(t)
			target := testTarget()
			started := time.Now().Add(-2 * time.Second)
			info := &relaycommon.RelayInfo{
				UsingGroup: target.Group, OriginModelName: target.Model, TokenId: 7,
				IsStream: true, StartTime: started, FirstResponseTime: started.Add(10 * time.Millisecond),
				PerformanceOutputTokens: 20,
			}
			AttachRelayObserver(info)
			require.NotNil(t, info.ChannelStatusOutput)
			info.ChannelStatusOutput.Observe([]byte(`{"type":"response.created","response":{"status":"in_progress"}}`), info.FirstResponseTime)
			info.ChannelStatusOutput.Observe([]byte(payload), started.Add(time.Second))
			RecordRelayResult(info, nil)

			var history GroupHistory
			require.Eventually(t, func() bool {
				var err error
				history, err = GetGroupHistory(context.Background(), target.Group, []string{target.Model}, time.Now())
				return err == nil && len(history.RealSamples) == 1
			}, time.Second, time.Millisecond)
			sample := history.RealSamples[0]
			assert.Equal(t, int64(1000), sample.TTFTMs)
			assert.Equal(t, "healthy", sample.Status)
			assert.Zero(t, sample.TPS)
		})
	}
}
