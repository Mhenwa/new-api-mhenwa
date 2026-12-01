package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	DefaultChargeGuardWindow    = 10
	DefaultChargeGuardMax       = 4
	DefaultChargeGuardThreshold = 750000
	MaxChargeGuardWindow        = 1000
)

// TokenChargeGuardSnapshot is read from the primary database, never from a
// token cache whose mutable quota counters may not yet have reached the DB.
type TokenChargeGuardSnapshot struct {
	Epoch     int64
	Disabled  bool
	Tripped   bool
	Status    int
	Window    int
	Max       int
	Threshold int
}

type tokenChargeGuardEvent struct {
	ID    string `json:"id"`
	Quota int    `json:"quota"`
}

func (token *Token) NormalizeChargeGuard() {
	if token.ChargeGuardWindow == 0 {
		token.ChargeGuardWindow = DefaultChargeGuardWindow
		token.ChargeGuardMax = DefaultChargeGuardMax
		token.ChargeGuardThreshold = DefaultChargeGuardThreshold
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
	return nil
}

func GetTokenChargeGuard(tokenID int) (TokenChargeGuardSnapshot, error) {
	var token Token
	if err := DB.Select("id", "status", "charge_guard_epoch", "charge_guard_disabled", "charge_guard_tripped", "charge_guard_window", "charge_guard_max", "charge_guard_threshold").First(&token, tokenID).Error; err != nil {
		return TokenChargeGuardSnapshot{}, err
	}
	token.NormalizeChargeGuard()
	return TokenChargeGuardSnapshot{Epoch: token.ChargeGuardEpoch, Disabled: token.ChargeGuardDisabled,
		Tripped: token.ChargeGuardTripped, Status: token.Status, Window: token.ChargeGuardWindow,
		Max: token.ChargeGuardMax, Threshold: token.ChargeGuardThreshold}, nil
}

// RecordTokenCharge records an absolute, finalized charge exactly once per
// logical request. All gateways serialize through a database compare-and-swap;
// a guard trip changes status in the same atomic statement as its rolling state.
// It never invalidates quota caches or changes an amount already billed.
func RecordTokenCharge(tokenID int, epoch int64, requestID string, quota int) (bool, error) {
	return recordTokenCharge(DB, tokenID, epoch, requestID, quota)
}

func recordTokenCharge(db *gorm.DB, tokenID int, epoch int64, requestID string, quota int) (bool, error) {
	if tokenID <= 0 || requestID == "" || len(requestID) > 256 || quota < 0 || quota > common.MaxQuota {
		return false, errors.New("invalid finalized token charge")
	}
	digest := sha256.Sum256([]byte(requestID))
	// 128 bits retain collision resistance for opaque request identities and
	// keep the largest 1000-entry history inside portable MySQL TEXT storage.
	id := hex.EncodeToString(digest[:16])
	for range 64 {
		var token Token
		if err := db.Select("id", "status", "charge_guard_epoch", "charge_guard_disabled", "charge_guard_tripped", "charge_guard_window", "charge_guard_max", "charge_guard_threshold", "charge_guard_state").First(&token, tokenID).Error; err != nil {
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
		window, maxCount, threshold := token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold
		token.NormalizeChargeGuard()
		if err := token.ValidateChargeGuard(); err != nil {
			return false, err
		}
		events := make([]tokenChargeGuardEvent, 0, token.ChargeGuardWindow)
		if token.ChargeGuardState != "" {
			if err := common.UnmarshalJsonStr(token.ChargeGuardState, &events); err != nil {
				return false, fmt.Errorf("invalid charge monitoring history for token %d", tokenID)
			}
		}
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
		count := 0
		for _, event := range events {
			if event.Quota > token.ChargeGuardThreshold {
				count++
			}
		}
		tripped := count > token.ChargeGuardMax
		raw, err := common.Marshal(events)
		if err != nil {
			return false, err
		}
		if string(raw) == token.ChargeGuardState && !tripped {
			return false, nil
		}
		updates := map[string]any{"charge_guard_state": string(raw)}
		if tripped {
			updates["status"], updates["charge_guard_tripped"] = common.TokenStatusDisabled, true
		}
		result := db.Model(&Token{}).Where("id = ? AND status = ? AND charge_guard_epoch = ? AND charge_guard_disabled = ? AND charge_guard_tripped = ? AND charge_guard_window = ? AND charge_guard_max = ? AND charge_guard_threshold = ? AND COALESCE(charge_guard_state, '') = ?",
			tokenID, common.TokenStatusEnabled, epoch, false, false, window, maxCount, threshold, token.ChargeGuardState).Updates(updates)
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
		if err := lockForUpdate(tx).Select("id", "status", "charge_guard_disabled", "charge_guard_window", "charge_guard_max", "charge_guard_threshold", "charge_guard_tripped", "charge_guard_epoch").First(&current, token.Id).Error; err != nil {
			return err
		}
		current.NormalizeChargeGuard()
		if token.ChargeGuardStatusOnly {
			token.ChargeGuardDisabled, token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold = current.ChargeGuardDisabled, current.ChargeGuardWindow, current.ChargeGuardMax, current.ChargeGuardThreshold
			token.ChargeGuardReset = token.Status == common.TokenStatusEnabled && current.ChargeGuardTripped
		}
		token.NormalizeChargeGuard()
		if err := token.ValidateChargeGuard(); err != nil {
			return err
		}
		reset := token.ChargeGuardReset || token.ChargeGuardDisabled != current.ChargeGuardDisabled || token.ChargeGuardWindow != current.ChargeGuardWindow || token.ChargeGuardMax != current.ChargeGuardMax || token.ChargeGuardThreshold != current.ChargeGuardThreshold
		updates := map[string]any{"name": token.Name, "status": token.Status, "expired_time": token.ExpiredTime, "remain_quota": token.RemainQuota, "unlimited_quota": token.UnlimitedQuota,
			"model_limits_enabled": token.ModelLimitsEnabled, "model_limits": token.ModelLimits, "allow_ips": token.AllowIps, "group": token.Group, "cross_group_retry": token.CrossGroupRetry, "auto_groups": token.AutoGroups,
			"auto_group_timeout_seconds": token.AutoGroupTimeoutSeconds, "auto_group_affinity_seconds": token.AutoGroupAffinitySeconds, "allow_user_quota_query": token.AllowUserQuotaQuery,
			"charge_guard_disabled": token.ChargeGuardDisabled, "charge_guard_window": token.ChargeGuardWindow, "charge_guard_max": token.ChargeGuardMax, "charge_guard_threshold": token.ChargeGuardThreshold}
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
		}
		return tx.Model(&Token{}).Where("id = ?", token.Id).Updates(updates).Error
	})
	if err == nil {
		token.ChargeGuardReset = false
		token.ChargeGuardStatusOnly = false
	}
	return err
}
