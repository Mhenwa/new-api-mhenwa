package channelstatus

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const TargetsEnv = "CHANNEL_STATUS_MONITOR_TARGETS"

// TargetsOption is the database-backed override for the monitor target list.
// An explicitly persisted empty list disables probing and intentionally takes
// precedence over the environment fallback.
const TargetsOption = "channel_status.targets"

const (
	ProbeProtocolChatCompletions = "chat_completions"
	ProbeProtocolResponses       = "responses"
)

const (
	ProbeClientDefault           = "default"
	ProbeClientCodex             = "codex"
	ProbeClientClaudeCode        = "claude_code"
	ProbeClientOpenCode          = "opencode"
	ProbeClientDsh               = "dsh"
	ProbeClientAvailabilityCheck = "availability_check"
)

const (
	defaultIntervalSeconds = 300
	defaultTimeoutSeconds  = 30
	defaultMaxOutputTokens = 8
	maxProbeOutputTokens   = 4096
	maxTargets             = 100
	maxVendorNameRunes     = 64
)

type Target struct {
	Group           string `json:"group"`
	Model           string `json:"model"`
	ProbeTokenID    int    `json:"probe_token_id"`
	IntervalSeconds int    `json:"interval_seconds,omitempty"`
	TimeoutSeconds  int    `json:"timeout_seconds,omitempty"`
	ProbeProtocol   string `json:"probe_protocol,omitempty"`
	MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
	Vendor          string `json:"vendor,omitempty"`
	ProbeClient     string `json:"probe_client,omitempty"`
}

func LoadTargets() ([]Target, error) {
	targets, _, err := LoadTargetsWithSource()
	return targets, err
}

// LoadTargetsWithSource returns the effective target list and its source. The
// option map is refreshed by the normal New API option synchronizer, so an
// administrator update is picked up by all nodes without a process restart.
func LoadTargetsWithSource() ([]Target, string, error) {
	raw, source := configuredTargetsRaw()
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, source, nil
	}

	var targets []Target
	if err := common.UnmarshalJsonStr(raw, &targets); err != nil {
		return nil, source, fmt.Errorf("invalid channel status target JSON")
	}
	if err := ValidateTargets(targets); err != nil {
		return nil, source, err
	}
	return targets, source, nil
}

func configuredTargetsRaw() (string, string) {
	common.OptionMapRWMutex.RLock()
	value, configured := common.OptionMap[TargetsOption]
	common.OptionMapRWMutex.RUnlock()
	if configured {
		return value, "database"
	}
	envValue := os.Getenv(TargetsEnv)
	if strings.TrimSpace(envValue) == "" {
		return "", "none"
	}
	return envValue, "environment"
}

func ValidateTargets(targets []Target) error {
	if len(targets) > maxTargets {
		return fmt.Errorf("%s supports at most %d targets", TargetsEnv, maxTargets)
	}
	seen := make(map[string]struct{}, len(targets))
	seenProbeTokens := make(map[int]struct{}, len(targets))
	groupVendors := make(map[string]string, len(targets))
	for i := range targets {
		targets[i].Group = strings.TrimSpace(targets[i].Group)
		targets[i].Model = strings.TrimSpace(targets[i].Model)
		if targets[i].Group == "" || targets[i].Group == "auto" || targets[i].Model == "" {
			return errors.New("each channel status target requires a concrete group and model")
		}
		if strings.ContainsFunc(targets[i].Vendor, unicode.IsControl) {
			return errors.New("channel status vendor names must not contain control characters")
		}
		targets[i].Vendor = strings.TrimSpace(targets[i].Vendor)
		if utf8.RuneCountInString(targets[i].Vendor) > maxVendorNameRunes {
			return errors.New("channel status vendor names must be at most 64 characters")
		}
		if vendor, exists := groupVendors[targets[i].Group]; exists && vendor != targets[i].Vendor {
			return errors.New("all channel status targets in the same group must use the same vendor")
		}
		groupVendors[targets[i].Group] = targets[i].Vendor
		if targets[i].ProbeTokenID <= 0 {
			return errors.New("each channel status target requires a positive probe token ID")
		}
		if _, exists := seenProbeTokens[targets[i].ProbeTokenID]; exists {
			return errors.New("each channel status probe token ID must be unique")
		}
		seenProbeTokens[targets[i].ProbeTokenID] = struct{}{}
		if targets[i].IntervalSeconds == 0 {
			targets[i].IntervalSeconds = defaultIntervalSeconds
		}
		if targets[i].IntervalSeconds < 60 || targets[i].IntervalSeconds > 3600 {
			return errors.New("channel status probe interval must be between 60 and 3600 seconds")
		}
		if targets[i].TimeoutSeconds == 0 {
			targets[i].TimeoutSeconds = defaultTimeoutSeconds
		}
		if targets[i].TimeoutSeconds < 5 || targets[i].TimeoutSeconds > 120 {
			return errors.New("channel status probe timeout must be between 5 and 120 seconds")
		}
		if targets[i].ProbeProtocol == "" {
			targets[i].ProbeProtocol = ProbeProtocolChatCompletions
		}
		if targets[i].ProbeProtocol != ProbeProtocolChatCompletions && targets[i].ProbeProtocol != ProbeProtocolResponses {
			return errors.New("channel status probe protocol must be chat_completions or responses")
		}
		if targets[i].ProbeClient == "" {
			targets[i].ProbeClient = ProbeClientDefault
		}
		switch targets[i].ProbeClient {
		case ProbeClientDefault, ProbeClientCodex, ProbeClientClaudeCode, ProbeClientOpenCode, ProbeClientDsh, ProbeClientAvailabilityCheck:
		default:
			return errors.New("Select a valid simulated client")
		}
		if targets[i].MaxOutputTokens == 0 {
			targets[i].MaxOutputTokens = defaultMaxOutputTokens
		}
		if targets[i].MaxOutputTokens < 1 || targets[i].MaxOutputTokens > maxProbeOutputTokens {
			return errors.New("channel status probe output limit must be between 1 and 4096 tokens")
		}
		key := targetKey(targets[i].Group, targets[i].Model)
		if _, exists := seen[key]; exists {
			return errors.New("channel status group/model targets must be unique")
		}
		seen[key] = struct{}{}
	}
	return nil
}

func targetKey(group, model string) string {
	sum := sha256.Sum256([]byte(group + "\x00" + model))
	return hex.EncodeToString(sum[:16])
}

func findTarget(targets []Target, group, model string) (Target, bool) {
	for _, target := range targets {
		if target.Group == group && target.Model == model {
			return target, true
		}
	}
	return Target{}, false
}

func isMonitoredGroup(targets []Target, group string) bool {
	for _, target := range targets {
		if target.Group == group {
			return true
		}
	}
	return false
}
