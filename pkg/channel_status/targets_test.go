package channelstatus

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadTargetsUsesDatabaseOptionOverEnvironment(t *testing.T) {
	previous := common.OptionMap
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{
		TargetsOption: `[{"group":"database-group","model":"db-model","probe_token_id":7}]`,
	}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previous
		common.OptionMapRWMutex.Unlock()
	})
	t.Setenv(TargetsEnv, `[{"group":"environment-group","model":"env-model","probe_token_id":8}]`)

	targets, source, err := LoadTargetsWithSource()
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.Equal(t, "database", source)
	assert.Equal(t, "database-group", targets[0].Group)
	assert.Equal(t, 300, targets[0].IntervalSeconds)
	assert.Equal(t, 30, targets[0].TimeoutSeconds)
	assert.Equal(t, ProbeProtocolChatCompletions, targets[0].ProbeProtocol)
	assert.Equal(t, ProbeClientDefault, targets[0].ProbeClient)
	assert.Equal(t, 8, targets[0].MaxOutputTokens)
	assert.Empty(t, targets[0].Vendor, "legacy configuration remains unassigned")
	assert.True(t, IsConfigured())
}

func TestEmptyDatabaseOptionDisablesEnvironmentFallback(t *testing.T) {
	previous := common.OptionMap
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{TargetsOption: "[]"}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previous
		common.OptionMapRWMutex.Unlock()
	})
	t.Setenv(TargetsEnv, `[{"group":"environment-group","model":"env-model","probe_token_id":8}]`)

	targets, source, err := LoadTargetsWithSource()
	require.NoError(t, err)
	assert.Empty(t, targets)
	assert.Equal(t, "database", source)
	assert.False(t, IsConfigured())
}

func TestEffectiveConfigurationControlsObservation(t *testing.T) {
	previous := common.OptionMap
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previous
		common.OptionMapRWMutex.Unlock()
	})
	for _, test := range []struct {
		name        string
		options     map[string]string
		environment string
		configured  bool
	}{
		{"none", map[string]string{}, "", false},
		{"database only", map[string]string{TargetsOption: `[{"group":"default","model":"test","probe_token_id":1}]`}, "", true},
		{"environment fallback", map[string]string{}, `[{"group":"default","model":"test","probe_token_id":1}]`, true},
		{"empty environment", map[string]string{}, `[]`, false},
		{"invalid database blocks environment", map[string]string{TargetsOption: `invalid`}, `[{"group":"default","model":"test","probe_token_id":1}]`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			common.OptionMapRWMutex.Lock()
			common.OptionMap = test.options
			common.OptionMapRWMutex.Unlock()
			t.Setenv(TargetsEnv, test.environment)
			assert.Equal(t, test.configured, IsConfigured())
		})
	}
}

func TestValidateTargetsRejectsInvalidConfiguration(t *testing.T) {
	for _, test := range []struct {
		name string
		json string
	}{
		{"automatic group", `[{"group":"auto","model":"test","probe_token_id":1}]`},
		{"missing group", `[{"model":"test","probe_token_id":1}]`},
		{"missing model", `[{"group":"default","probe_token_id":1}]`},
		{"invalid token", `[{"group":"default","model":"test","probe_token_id":0}]`},
		{"short interval", `[{"group":"default","model":"test","probe_token_id":1,"interval_seconds":59}]`},
		{"long timeout", `[{"group":"default","model":"test","probe_token_id":1,"timeout_seconds":121}]`},
		{"duplicate target", `[{"group":"default","model":"test","probe_token_id":1},{"group":" default ","model":"test","probe_token_id":2}]`},
		{"reused token", `[{"group":"default","model":"test","probe_token_id":1},{"group":"default","model":"other","probe_token_id":1}]`},
		{"unsupported protocol", `[{"group":"default","model":"test","probe_token_id":1,"probe_protocol":"messages"}]`},
		{"unsupported client", `[{"group":"default","model":"test","probe_token_id":1,"probe_client":"unknown"}]`},
		{"negative output limit", `[{"group":"default","model":"test","probe_token_id":1,"max_output_tokens":-1}]`},
		{"excessive output limit", `[{"group":"default","model":"test","probe_token_id":1,"max_output_tokens":4097}]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var targets []Target
			require.NoError(t, common.UnmarshalJsonStr(test.json, &targets))
			require.Error(t, ValidateTargets(targets))
		})
	}
}

func TestValidateTargetsPreservesConfiguredOrderAndPerTargetProbeSettings(t *testing.T) {
	var targets []Target
	require.NoError(t, common.UnmarshalJsonStr(`[
		{"group":"z-last-alphabetically","model":"responses-only","probe_token_id":1,"probe_protocol":"responses","max_output_tokens":64,"probe_client":"codex"},
		{"group":"a-first-alphabetically","model":"chat-model","probe_token_id":2,"probe_protocol":"chat_completions","max_output_tokens":4096,"probe_client":"claude_code"},
		{"group":"minimum","model":"chat-model","probe_token_id":3,"max_output_tokens":1,"probe_client":"opencode"},
		{"group":"dsh-group","model":"chat-model","probe_token_id":4,"probe_client":"dsh"},
		{"group":"availability-group","model":"responses-model","probe_token_id":5,"probe_protocol":"responses","probe_client":"availability_check"}
	]`, &targets))
	require.NoError(t, ValidateTargets(targets))
	assert.Equal(t, "z-last-alphabetically", targets[0].Group)
	assert.Equal(t, ProbeProtocolResponses, targets[0].ProbeProtocol)
	assert.Equal(t, 64, targets[0].MaxOutputTokens)
	assert.Equal(t, ProbeClientCodex, targets[0].ProbeClient)
	assert.Equal(t, "a-first-alphabetically", targets[1].Group)
	assert.Equal(t, 4096, targets[1].MaxOutputTokens)
	assert.Equal(t, ProbeClientClaudeCode, targets[1].ProbeClient)
	assert.Equal(t, 1, targets[2].MaxOutputTokens)
	assert.Equal(t, ProbeClientOpenCode, targets[2].ProbeClient)
	assert.Equal(t, ProbeClientDsh, targets[3].ProbeClient)
	assert.Equal(t, defaultMaxOutputTokens, targets[3].MaxOutputTokens)
	assert.Equal(t, "availability_check", targets[4].ProbeClient)
	assert.Equal(t, ProbeProtocolResponses, targets[4].ProbeProtocol)
}

func TestValidateTargetsNormalizesGroupVendors(t *testing.T) {
	for _, test := range []struct {
		name, first, second, want, wantError string
	}{
		{name: "legacy unassigned group"},
		{name: "same vendor after trimming", first: "  厂商 A  ", second: "厂商 A", want: "厂商 A"},
		{name: "unicode name at limit", first: strings.Repeat("厂", 64), second: strings.Repeat("厂", 64), want: strings.Repeat("厂", 64)},
		{name: "name exceeds limit", first: strings.Repeat("厂", 65), wantError: "at most 64 characters"},
		{name: "embedded control", first: "Vendor\x00A", wantError: "control characters"},
		{name: "leading control is rejected before trim", first: "\tVendor", wantError: "control characters"},
		{name: "C1 control", first: "Vendor\u0085A", wantError: "control characters"},
		{name: "conflicting vendors", first: "Vendor A", second: "Vendor B", wantError: "same vendor"},
		{name: "assigned and unassigned conflict", first: "Vendor A", wantError: "same vendor"},
	} {
		t.Run(test.name, func(t *testing.T) {
			targets := []Target{
				{Group: " group ", Model: "first", ProbeTokenID: 1, Vendor: test.first},
				{Group: "group", Model: "second", ProbeTokenID: 2, Vendor: test.second},
			}
			err := ValidateTargets(targets)
			if test.wantError != "" {
				require.ErrorContains(t, err, test.wantError)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want, targets[0].Vendor)
			assert.Equal(t, test.want, targets[1].Vendor)
			assert.Equal(t, "first", targets[0].Model)
			assert.Equal(t, "second", targets[1].Model)
		})
	}
}
