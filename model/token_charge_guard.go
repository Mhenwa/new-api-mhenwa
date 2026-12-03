package model

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	DefaultChargeGuardWindow         = 10
	DefaultChargeGuardMax            = 4
	DefaultChargeGuardThreshold      = 750000
	MaxChargeGuardWindow             = 1000
	DefaultChargeGuardCacheWindow    = 10
	DefaultChargeGuardCacheMax       = 4
	DefaultChargeGuardCacheThreshold = 50
)

// TokenChargeGuardSnapshot is read from the primary database, never from a
// token cache whose mutable quota counters may not yet have reached the DB.
type TokenChargeGuardSnapshot struct {
	Epoch          int64
	Disabled       bool
	Tripped        bool
	Status         int
	Window         int
	Max            int
	Threshold      int
	CostDisabled   bool
	CacheEnabled   bool
	CacheWindow    int
	CacheMax       int
	CacheThreshold float64
}

type tokenChargeGuardEvent struct {
	ID    string `json:"id"`
	Quota int    `json:"quota"`
}

// The independent cache window uses tuples so 1000 full-precision rates and
// opaque 128-bit request identities fit every supported database's TEXT type.
type tokenCacheGuardEvent struct {
	ID   string
	Rate float64
}

func (event tokenCacheGuardEvent) MarshalJSON() ([]byte, error) {
	return common.Marshal([2]any{event.ID, event.Rate})
}

func (event *tokenCacheGuardEvent) UnmarshalJSON(data []byte) error {
	var values []json.RawMessage
	if err := common.Unmarshal(data, &values); err != nil || len(values) != 2 {
		return errors.New("invalid cache monitoring event")
	}
	if err := common.Unmarshal(values[0], &event.ID); err != nil {
		return err
	}
	id, err := base64.RawURLEncoding.DecodeString(event.ID)
	if err != nil || len(id) != 16 || string(values[1]) == "null" {
		return errors.New("invalid cache monitoring event")
	}
	if err := common.Unmarshal(values[1], &event.Rate); err != nil {
		return err
	}
	if math.IsNaN(event.Rate) || math.IsInf(event.Rate, 0) || event.Rate < 0 || event.Rate > 100 {
		return errors.New("invalid cache monitoring event")
	}
	return nil
}

func (token *Token) NormalizeChargeGuard() {
	if token.ChargeGuardWindow == 0 {
		token.ChargeGuardWindow = DefaultChargeGuardWindow
		token.ChargeGuardMax = DefaultChargeGuardMax
		token.ChargeGuardThreshold = DefaultChargeGuardThreshold
	}
	if token.ChargeGuardCacheWindow == 0 {
		token.ChargeGuardCacheWindow = DefaultChargeGuardCacheWindow
		token.ChargeGuardCacheMax = DefaultChargeGuardCacheMax
		token.ChargeGuardCacheThreshold = DefaultChargeGuardCacheThreshold
	}
}

func (token *Token) ValidateChargeGuard() error {
	if token.ChargeGuardWindow < 1 || token.ChargeGuardWindow > MaxChargeGuardWindow {
		return common.NewMessage("Charge monitoring window must be between 1 and 1000 requests")
	}
	if token.ChargeGuardMax < 0 || token.ChargeGuardMax >= token.ChargeGuardWindow {
		return common.NewMessage("Charge monitoring count must be non-negative and less than the request window")
	}
	if token.ChargeGuardThreshold < 1 || token.ChargeGuardThreshold > common.MaxQuota {
		return common.NewMessage("Charge monitoring threshold is outside the valid quota range")
	}
	if token.ChargeGuardCacheWindow < 1 || token.ChargeGuardCacheWindow > MaxChargeGuardWindow {
		return common.NewMessage("Cache monitoring window must be between 1 and 1000 requests")
	}
	if token.ChargeGuardCacheMax < 0 || token.ChargeGuardCacheMax >= token.ChargeGuardCacheWindow {
		return common.NewMessage("Cache monitoring count must be non-negative and less than the request window")
	}
	if math.IsNaN(token.ChargeGuardCacheThreshold) || math.IsInf(token.ChargeGuardCacheThreshold, 0) || token.ChargeGuardCacheThreshold < 0 || token.ChargeGuardCacheThreshold > 100 {
		return common.NewMessage("Cache monitoring threshold must be between 0 and 100 percent")
	}
	return nil
}

func GetTokenChargeGuard(tokenID int) (TokenChargeGuardSnapshot, error) {
	var token Token
	if err := DB.Select("id", "status", "charge_guard_epoch", "charge_guard_disabled", "charge_guard_tripped", "charge_guard_window", "charge_guard_max", "charge_guard_threshold", "charge_guard_cost_disabled", "charge_guard_cache_enabled", "charge_guard_cache_window", "charge_guard_cache_max", "charge_guard_cache_threshold").First(&token, tokenID).Error; err != nil {
		return TokenChargeGuardSnapshot{}, err
	}
	token.NormalizeChargeGuard()
	return TokenChargeGuardSnapshot{Epoch: token.ChargeGuardEpoch, Disabled: token.ChargeGuardDisabled,
		Tripped: token.ChargeGuardTripped, Status: token.Status, Window: token.ChargeGuardWindow,
		Max: token.ChargeGuardMax, Threshold: token.ChargeGuardThreshold,
		CostDisabled: token.ChargeGuardCostDisabled, CacheEnabled: token.ChargeGuardCacheEnabled,
		CacheWindow: token.ChargeGuardCacheWindow, CacheMax: token.ChargeGuardCacheMax, CacheThreshold: token.ChargeGuardCacheThreshold}, nil
}

// RecordTokenCharge records an absolute, finalized charge exactly once per
// logical request. All gateways serialize through a database compare-and-swap;
// a guard trip changes status in the same atomic statement as its rolling state.
// It never invalidates quota caches or changes an amount already billed.
func RecordTokenCharge(tokenID int, epoch int64, requestID string, quota int, cacheHitRate ...*float64) (bool, error) {
	return recordTokenCharge(DB, tokenID, epoch, requestID, quota, cacheHitRate...)
}

func recordTokenCharge(db *gorm.DB, tokenID int, epoch int64, requestID string, quota int, cacheHitRate ...*float64) (bool, error) {
	if tokenID <= 0 || requestID == "" || len(requestID) > 256 || quota < 0 || quota > common.MaxQuota {
		return false, errors.New("invalid finalized token charge")
	}
	if len(cacheHitRate) > 1 {
		return false, errors.New("invalid finalized cache hit rate")
	}
	var cacheRate *float64
	if len(cacheHitRate) == 1 && cacheHitRate[0] != nil {
		rate := *cacheHitRate[0]
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 100 {
			return false, errors.New("invalid finalized cache hit rate")
		}
		cacheRate = &rate
	}
	digest := sha256.Sum256([]byte(requestID))
	// 128 bits retain collision resistance for opaque request identities and
	// keep the largest 1000-entry history inside portable MySQL TEXT storage.
	id := hex.EncodeToString(digest[:16])
	cacheID := base64.RawURLEncoding.EncodeToString(digest[:16])
	for range 64 {
		var token Token
		if err := db.Select("id", "status", "charge_guard_epoch", "charge_guard_disabled", "charge_guard_tripped", "charge_guard_window", "charge_guard_max", "charge_guard_threshold", "charge_guard_state", "charge_guard_cost_disabled", "charge_guard_cache_enabled", "charge_guard_cache_window", "charge_guard_cache_max", "charge_guard_cache_threshold", "charge_guard_cache_state").First(&token, tokenID).Error; err != nil {
			return false, err
		}
		if token.ChargeGuardEpoch != epoch || token.ChargeGuardDisabled {
			return false, nil
		}
		if token.ChargeGuardTripped {
			return true, nil
		}
		if token.Status != common.TokenStatusEnabled {
			return false, nil
		}
		casWindow, casMax, casThreshold := token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold
		casCacheWindow, casCacheMax, casCacheThreshold := token.ChargeGuardCacheWindow, token.ChargeGuardCacheMax, token.ChargeGuardCacheThreshold
		casCostDisabled, casCacheEnabled := token.ChargeGuardCostDisabled, token.ChargeGuardCacheEnabled
		token.NormalizeChargeGuard()
		if err := token.ValidateChargeGuard(); err != nil {
			return false, err
		}
		if token.ChargeGuardCostDisabled && !token.ChargeGuardCacheEnabled {
			return false, nil
		}
		events := make([]tokenChargeGuardEvent, 0, token.ChargeGuardWindow)
		if !token.ChargeGuardCostDisabled && token.ChargeGuardState != "" {
			if err := common.UnmarshalJsonStr(token.ChargeGuardState, &events); err != nil {
				return false, fmt.Errorf("invalid charge monitoring history for token %d", tokenID)
			}
		}
		if !token.ChargeGuardCostDisabled {
			found := false
			for i := range events {
				if events[i].ID == id {
					events[i].Quota = quota
					found = true
					break
				}
			}
			if !found {
				events = append(events, tokenChargeGuardEvent{ID: id, Quota: quota})
			}
			if len(events) > token.ChargeGuardWindow {
				events = events[len(events)-token.ChargeGuardWindow:]
			}
		}
		count := 0
		for _, event := range events {
			if event.Quota > token.ChargeGuardThreshold {
				count++
			}
		}
		cacheEvents := make([]tokenCacheGuardEvent, 0, token.ChargeGuardCacheWindow)
		if token.ChargeGuardCacheEnabled && token.ChargeGuardCacheState != "" {
			if err := common.UnmarshalJsonStr(token.ChargeGuardCacheState, &cacheEvents); err != nil {
				return false, fmt.Errorf("invalid cache monitoring history for token %d", tokenID)
			}
		}
		if token.ChargeGuardCacheEnabled && cacheRate != nil {
			found := false
			for i := range cacheEvents {
				if cacheEvents[i].ID == cacheID {
					cacheEvents[i].Rate = *cacheRate
					found = true
					break
				}
			}
			if !found {
				cacheEvents = append(cacheEvents, tokenCacheGuardEvent{ID: cacheID, Rate: *cacheRate})
			}
			if len(cacheEvents) > token.ChargeGuardCacheWindow {
				cacheEvents = cacheEvents[len(cacheEvents)-token.ChargeGuardCacheWindow:]
			}
		}
		lowCacheCount := 0
		for _, event := range cacheEvents {
			if event.Rate < token.ChargeGuardCacheThreshold {
				lowCacheCount++
			}
		}
		tripped := (token.ChargeGuardCostDisabled || count > token.ChargeGuardMax) &&
			(!token.ChargeGuardCacheEnabled || lowCacheCount > token.ChargeGuardCacheMax)
		costState, cacheState := token.ChargeGuardState, token.ChargeGuardCacheState
		if !token.ChargeGuardCostDisabled {
			raw, err := common.Marshal(events)
			if err != nil {
				return false, err
			}
			costState = string(raw)
		}
		if token.ChargeGuardCacheEnabled && cacheRate != nil {
			raw, err := common.Marshal(cacheEvents)
			if err != nil {
				return false, err
			}
			cacheState = string(raw)
		}
		if costState == token.ChargeGuardState && cacheState == token.ChargeGuardCacheState && !tripped {
			return false, nil
		}
		updates := map[string]any{"charge_guard_state": costState, "charge_guard_cache_state": cacheState}
		if tripped {
			updates["status"], updates["charge_guard_tripped"] = common.TokenStatusDisabled, true
		}
		result := db.Model(&Token{}).Where("id = ? AND status = ? AND charge_guard_epoch = ? AND charge_guard_disabled = ? AND charge_guard_tripped = ? AND charge_guard_window = ? AND charge_guard_max = ? AND charge_guard_threshold = ? AND charge_guard_cost_disabled = ? AND charge_guard_cache_enabled = ? AND charge_guard_cache_window = ? AND charge_guard_cache_max = ? AND charge_guard_cache_threshold = ? AND COALESCE(charge_guard_state, '') = ? AND COALESCE(charge_guard_cache_state, '') = ?",
			tokenID, common.TokenStatusEnabled, epoch, false, false, casWindow, casMax, casThreshold,
			casCostDisabled, casCacheEnabled, casCacheWindow, casCacheMax, casCacheThreshold,
			token.ChargeGuardState, token.ChargeGuardCacheState).Updates(updates)
		if result.Error != nil {
			return false, result.Error
		}
		if result.RowsAffected == 1 {
			if tripped {
				common.SysLog(fmt.Sprintf("abnormal charge monitoring disabled token %d (window=%d, expensive=%d, threshold=%d)", tokenID, token.ChargeGuardWindow, count, token.ChargeGuardThreshold))
			}
			return tripped, nil
		}
	}
	return false, errors.New("charge monitoring update conflicted with concurrent requests")
}

// Preserve the counter hash while fencing metadata hydration; a DEL here would
// lose reservations or batched quota deltas not yet persisted in the database.
func invalidateTokenMetadataForMutation(key string) error {
	if !common.RedisEnabled || key == "" {
		return nil
	}
	ctx := context.Background()
	if err := common.RDB.Set(ctx, getTokenCacheFenceKey(key), 1, time.Duration(tokenCacheFenceSeconds)*time.Second).Err(); err != nil {
		return err
	}
	return common.RDB.HDel(ctx, getTokenCacheKey(key), "CacheMAC").Err()
}

func updateTokenWithChargeGuard(token *Token) error {
	err := DB.Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&Token{}).Where("id = ?", token.Id).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		var current Token
		if err := lockForUpdate(tx).Select("id", "status", "charge_guard_disabled", "charge_guard_window", "charge_guard_max", "charge_guard_threshold", "charge_guard_tripped", "charge_guard_epoch", "charge_guard_cost_disabled", "charge_guard_cache_enabled", "charge_guard_cache_window", "charge_guard_cache_max", "charge_guard_cache_threshold").First(&current, token.Id).Error; err != nil {
			return err
		}
		current.NormalizeChargeGuard()
		if token.ChargeGuardStatusOnly {
			token.ChargeGuardDisabled, token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold = current.ChargeGuardDisabled, current.ChargeGuardWindow, current.ChargeGuardMax, current.ChargeGuardThreshold
			token.ChargeGuardCostDisabled, token.ChargeGuardCacheEnabled = current.ChargeGuardCostDisabled, current.ChargeGuardCacheEnabled
			token.ChargeGuardCacheWindow, token.ChargeGuardCacheMax, token.ChargeGuardCacheThreshold = current.ChargeGuardCacheWindow, current.ChargeGuardCacheMax, current.ChargeGuardCacheThreshold
			token.ChargeGuardReset = token.Status == common.TokenStatusEnabled && current.ChargeGuardTripped
		}
		token.NormalizeChargeGuard()
		if err := token.ValidateChargeGuard(); err != nil {
			return err
		}
		reset := token.ChargeGuardReset || token.ChargeGuardDisabled != current.ChargeGuardDisabled || token.ChargeGuardWindow != current.ChargeGuardWindow || token.ChargeGuardMax != current.ChargeGuardMax || token.ChargeGuardThreshold != current.ChargeGuardThreshold ||
			token.ChargeGuardCostDisabled != current.ChargeGuardCostDisabled || token.ChargeGuardCacheEnabled != current.ChargeGuardCacheEnabled ||
			token.ChargeGuardCacheWindow != current.ChargeGuardCacheWindow || token.ChargeGuardCacheMax != current.ChargeGuardCacheMax || token.ChargeGuardCacheThreshold != current.ChargeGuardCacheThreshold
		updates := map[string]any{"name": token.Name, "status": token.Status, "expired_time": token.ExpiredTime, "remain_quota": token.RemainQuota, "unlimited_quota": token.UnlimitedQuota,
			"model_limits_enabled": token.ModelLimitsEnabled, "model_limits": token.ModelLimits, "allow_ips": token.AllowIps, "group": token.Group, "cross_group_retry": token.CrossGroupRetry, "auto_groups": token.AutoGroups,
			"auto_group_timeout_seconds": token.AutoGroupTimeoutSeconds, "auto_group_affinity_seconds": token.AutoGroupAffinitySeconds, "allow_user_quota_query": token.AllowUserQuotaQuery,
			"charge_guard_disabled": token.ChargeGuardDisabled, "charge_guard_window": token.ChargeGuardWindow, "charge_guard_max": token.ChargeGuardMax, "charge_guard_threshold": token.ChargeGuardThreshold,
			"charge_guard_cost_disabled": token.ChargeGuardCostDisabled, "charge_guard_cache_enabled": token.ChargeGuardCacheEnabled,
			"charge_guard_cache_window": token.ChargeGuardCacheWindow, "charge_guard_cache_max": token.ChargeGuardCacheMax, "charge_guard_cache_threshold": token.ChargeGuardCacheThreshold}
		if token.ChargeGuardStatusOnly {
			updates = map[string]any{"status": token.Status}
		}
		if current.ChargeGuardTripped && !token.ChargeGuardReset {
			updates["status"] = current.Status
			token.Status = current.Status
		}
		token.ChargeGuardEpoch, token.ChargeGuardTripped = current.ChargeGuardEpoch, current.ChargeGuardTripped
		if reset {
			token.ChargeGuardEpoch++
			token.ChargeGuardTripped = false
			updates["charge_guard_epoch"], updates["charge_guard_tripped"], updates["charge_guard_state"] = token.ChargeGuardEpoch, false, ""
			updates["charge_guard_cache_state"] = ""
		}
		return tx.Model(&Token{}).Where("id = ?", token.Id).Updates(updates).Error
	})
	if err == nil {
		token.ChargeGuardReset = false
		token.ChargeGuardStatusOnly = false
	}
	return err
}
