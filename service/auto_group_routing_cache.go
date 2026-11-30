package service

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

type autoGroupBinding struct {
	Version      int64  `json:"version,string"`
	Group        string `json:"group"`
	SucceededAt  int64  `json:"succeeded_at,string"`
	HistoryHash  string `json:"history_hash,omitempty"`
	HistoryCount int    `json:"history_count,omitempty"`
	expiresAt    int64
}

var autoGroupMemoryAffinity = struct {
	sync.Mutex
	version int64
	entries map[string]autoGroupBinding
}{entries: make(map[string]autoGroupBinding)}

var autoGroupAffinityNow = time.Now

// Server TIME plus a monotone clock gives B/D a common start ordering. Merely
// using each node's wall clock could let an older completion overwrite a newer
// one after clock skew. Redis failures never fall back to divergent node state.
const beginAutoGroupAffinityScript = `
local tm = redis.call('TIME')
local now = tonumber(tm[1]) * 1000000 + tonumber(tm[2])
local previous = tonumber(redis.call('GET', KEYS[1]) or '0')
local version = math.max(now, previous + 1)
local ticket = string.format('%.0f', version)
redis.call('SET', KEYS[1], ticket, 'PX', 86400000)
return {ticket, string.format('%.0f', now), redis.call('GET', KEYS[2]) or ''}
`

const rememberAutoGroupAffinityScript = `
local raw = redis.call('GET', KEYS[1])
if raw then
  local ok, previous = pcall(cjson.decode, raw)
  if not ok then return 0 end
  if tonumber(previous.version or 0) > tonumber(ARGV[1]) then return 0 end
  if ARGV[3] == '1' and tonumber(previous.version or 0) ~= tonumber(ARGV[2]) then return 0 end
elseif ARGV[3] == '1' and tonumber(ARGV[2]) ~= 0 then
  return 0
end
local tm = redis.call('TIME')
local value = cjson.decode(ARGV[4])
value.succeeded_at = string.format('%.0f', tonumber(tm[1]) * 1000000 + tonumber(tm[2]))
redis.call('SET', KEYS[1], cjson.encode(value), 'PX', ARGV[5])
return 1
`

func beginAutoGroupAffinity(key string) (autoGroupBinding, int64, int64, error) {
	if key == "" {
		key = "new-api:auto_group_affinity:v1:unbound"
	}
	if common.RedisEnabled {
		if common.RDB == nil {
			return autoGroupBinding{}, 0, 0, errors.New("auto group affinity Redis unavailable")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		values, err := common.RDB.Eval(ctx, beginAutoGroupAffinityScript, []string{"new-api:auto_group_affinity:v1:clock", key}).Slice()
		if err != nil || len(values) != 3 {
			return autoGroupBinding{}, 0, 0, errors.New("auto group affinity lookup failed")
		}
		versionText, versionOK := values[0].(string)
		nowText, nowOK := values[1].(string)
		bindingText, bindingOK := values[2].(string)
		if !versionOK || !nowOK || !bindingOK {
			return autoGroupBinding{}, 0, 0, errors.New("invalid auto group affinity cache response")
		}
		version, err := strconv.ParseInt(versionText, 10, 64)
		if err != nil {
			return autoGroupBinding{}, 0, 0, err
		}
		now, err := strconv.ParseInt(nowText, 10, 64)
		if err != nil {
			return autoGroupBinding{}, 0, 0, err
		}
		binding := autoGroupBinding{}
		if bindingText != "" && common.UnmarshalJsonStr(bindingText, &binding) != nil {
			return autoGroupBinding{}, 0, 0, errors.New("invalid auto group affinity binding")
		}
		return binding, version, now, nil
	}
	autoGroupMemoryAffinity.Lock()
	defer autoGroupMemoryAffinity.Unlock()
	now := autoGroupAffinityNow().UnixMicro()
	autoGroupMemoryAffinity.version = max(now, autoGroupMemoryAffinity.version+1)
	binding := autoGroupMemoryAffinity.entries[key]
	if binding.expiresAt <= now {
		delete(autoGroupMemoryAffinity.entries, key)
		binding = autoGroupBinding{}
	}
	return binding, autoGroupMemoryAffinity.version, now, nil
}

func rememberAutoGroupAffinity(key string, binding autoGroupBinding, observed int64, history bool, ttl time.Duration) error {
	if key == "" || ttl <= 0 || binding.Version <= 0 {
		return nil
	}
	if common.RedisEnabled {
		if common.RDB == nil {
			return errors.New("auto group affinity Redis unavailable")
		}
		payload, err := common.Marshal(binding)
		if err != nil {
			return err
		}
		historyCAS := "0"
		if history {
			historyCAS = "1"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		return common.RDB.Eval(ctx, rememberAutoGroupAffinityScript, []string{key}, binding.Version, observed, historyCAS, string(payload), ttl.Milliseconds()).Err()
	}
	autoGroupMemoryAffinity.Lock()
	defer autoGroupMemoryAffinity.Unlock()
	now := autoGroupAffinityNow().UnixMicro()
	previous, exists := autoGroupMemoryAffinity.entries[key]
	if exists && previous.expiresAt <= now {
		delete(autoGroupMemoryAffinity.entries, key)
		previous, exists = autoGroupBinding{}, false
	}
	if previous.Version > binding.Version || history && previous.Version != observed {
		return nil
	}
	if !exists && len(autoGroupMemoryAffinity.entries) >= 100_000 {
		for candidate, value := range autoGroupMemoryAffinity.entries {
			if value.expiresAt <= now {
				delete(autoGroupMemoryAffinity.entries, candidate)
			}
		}
		if len(autoGroupMemoryAffinity.entries) >= 100_000 {
			return nil
		}
	}
	binding.SucceededAt, binding.expiresAt = now, now+ttl.Microseconds()
	autoGroupMemoryAffinity.entries[key] = binding
	return nil
}
