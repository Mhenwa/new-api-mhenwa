package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

type autoGroupCorrelation struct {
	scope         string
	lookupKey     string
	writeKey      string
	history       bool
	historyHashes []string
	historyRoles  []string
}

// Fingerprints are length-delimited to avoid collisions between user-controlled
// separators. Only these digests, routing groups, versions and times are cached.
func autoGroupFingerprint(parts ...string) string {
	hash := sha256.New()
	for _, part := range parts {
		hash.Write([]byte(strconv.Itoa(len(part))))
		hash.Write([]byte{':'})
		hash.Write([]byte(part))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func autoGroupHistoryPrefixHash(hashes []string, count int) string {
	if count < 0 || count > len(hashes) {
		return ""
	}
	return autoGroupFingerprint(hashes[:count]...)
}

func autoGroupRequestCorrelation(c *gin.Context, modelName string, groups []string, timeout, affinity int) autoGroupCorrelation {
	result := autoGroupCorrelation{}
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	tokenID := common.GetContextKeyInt(c, constant.ContextKeyTokenId)
	if userID <= 0 || tokenID <= 0 || c.Request == nil || c.Request.URL == nil {
		return result
	}
	policy := append(slices.Clone(groups), strconv.Itoa(timeout), strconv.Itoa(affinity))
	result.scope = "new-api:auto_group_affinity:v1:" + autoGroupFingerprint(strconv.Itoa(userID), strconv.Itoa(tokenID),
		autoGroupRouteFamily(c.Request.URL.Path), modelName, autoGroupFingerprint(policy...))
	for _, header := range []string{"X-Session-Id", "Session-Id", "Session_id", "X-Thread-Id", "Thread-Id", "Thread_id", "X-Conversation-Id", "Conversation-Id"} {
		if value := strings.TrimSpace(c.Request.Header.Get(header)); value != "" {
			result.lookupKey = result.scope + ":explicit:" + autoGroupFingerprint(strings.ToLower(header), value)
			result.writeKey = result.lookupKey
			return result
		}
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return result
	}
	paths := []string{"prompt_cache_key", "session_id", "conversation_id", "thread_id", "conversation.id", "conversation", "metadata.session_id", "metadata.conversation_id", "metadata.thread_id", "previous_response_id"}
	values, err := common.ReadBodyJSONFields(storage, paths...)
	if err != nil {
		return result
	}
	for i, value := range values {
		if !value.Exists() || value.Type != ojson.String || strings.TrimSpace(value.String()) == "" {
			continue
		}
		if paths[i] == "previous_response_id" {
			result.lookupKey = result.scope + ":response:" + autoGroupFingerprint(value.String())
			return result
		}
		result.lookupKey = result.scope + ":explicit:" + autoGroupFingerprint(paths[i], value.String())
		result.writeKey = result.lookupKey
		return result
	}
	// Huge request histories stay independent rather than duplicating their raw
	// prompt buffers merely to improve cache affinity.
	if storage.Size() > 2<<20 {
		return result
	}
	body, err := storage.Bytes()
	if err != nil {
		return result
	}
	var payload map[string]common.RawMessage
	if common.Unmarshal(body, &payload) != nil {
		return result
	}
	for _, field := range []string{"messages", "contents", "input"} {
		var history []common.RawMessage
		if common.Unmarshal(payload[field], &history) != nil || len(history) == 0 {
			continue
		}
		hashes := make([]string, 0, len(history))
		roles := make([]string, 0, len(history))
		for _, item := range history {
			role := ojson.GetBytes(item, "role")
			if role.Type != ojson.String || !slices.Contains([]string{"system", "developer", "user", "assistant", "model", "tool"}, role.String()) {
				return result
			}
			canonical, err := canonicalAutoGroupJSON(item)
			if err != nil {
				return result
			}
			hashes = append(hashes, autoGroupFingerprint(string(canonical)))
			roles = append(roles, role.String())
		}
		// Arrays of independent inputs are not conversational history. Keep the
		// fallback to a user turn followed by an actual assistant/model turn.
		if roles[len(roles)-1] != "user" {
			return result
		}
		environment := make([]string, 0, 4)
		for _, key := range []string{"system", "instructions", "tools", "tool_choice"} {
			canonical, err := canonicalAutoGroupJSON(payload[key])
			if err != nil {
				return result
			}
			environment = append(environment, key, string(canonical))
		}
		result.history = true
		result.historyHashes = hashes
		result.historyRoles = roles
		anchorCount := slices.Index(roles, "user") + 1
		if anchorCount == 0 {
			return autoGroupCorrelation{}
		}
		result.lookupKey = result.scope + ":history:" + autoGroupFingerprint(field, autoGroupHistoryPrefixHash(hashes, anchorCount), autoGroupFingerprint(environment...))
		result.writeKey = result.lookupKey
		return result
	}
	return result
}

// Canonicalize objects without decoding numeric scalars to float64: different
// large integer values must never be collapsed into an identical history hash.
func canonicalAutoGroupJSON(raw common.RawMessage) ([]byte, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil
	}
	switch raw[0] {
	case '{':
		var object map[string]common.RawMessage
		if err := common.Unmarshal(raw, &object); err != nil {
			return nil, err
		}
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		var output bytes.Buffer
		output.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				output.WriteByte(',')
			}
			encoded, err := common.Marshal(key)
			if err != nil {
				return nil, err
			}
			output.Write(encoded)
			output.WriteByte(':')
			value, err := canonicalAutoGroupJSON(object[key])
			if err != nil {
				return nil, err
			}
			output.Write(value)
		}
		output.WriteByte('}')
		return output.Bytes(), nil
	case '[':
		var array []common.RawMessage
		if err := common.Unmarshal(raw, &array); err != nil {
			return nil, err
		}
		var output bytes.Buffer
		output.WriteByte('[')
		for i, item := range array {
			if i > 0 {
				output.WriteByte(',')
			}
			value, err := canonicalAutoGroupJSON(item)
			if err != nil {
				return nil, err
			}
			output.Write(value)
		}
		output.WriteByte(']')
		return output.Bytes(), nil
	case '"':
		var value string
		if err := common.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return common.Marshal(value)
	default:
		return raw, nil
	}
}
