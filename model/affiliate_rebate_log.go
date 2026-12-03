package model

import "github.com/QuantumNous/new-api/common"

const affiliateRebateWalletLogVersion = 1

const affiliateRebateSettlementSource = "approved_plan_settlement"

// AffiliateRebateLog is the user-safe view of a completed referral cashback.
type AffiliateRebateLog struct {
	ID                 int    `json:"id"`
	CreatedAt          int64  `json:"created_at"`
	RedeemerID         int    `json:"redeemer_id"`
	RedeemerUsername   string `json:"redeemer_username"`
	SourceQuota        int    `json:"source_quota"`
	RebateQuota        int    `json:"rebate_quota"`
	BalanceBeforeQuota int    `json:"balance_before_quota"`
	BalanceAfterQuota  int    `json:"balance_after_quota"`
}

type affiliateRebateLogOther struct {
	Source                string `json:"source"`
	WalletRebateLogVersion int    `json:"wallet_rebate_log_version"`
	RedeemerID            int    `json:"redeemer_id"`
	RedeemerUsername      string `json:"redeemer_username"`
	SourceQuota           int    `json:"source_quota"`
	RebateQuota           int    `json:"rebate_quota"`
	BalanceBeforeQuota    int    `json:"balance_before_quota"`
	BalanceAfterQuota     int    `json:"balance_after_quota"`
}

func affiliateRebateLogFromLog(log *Log) (*AffiliateRebateLog, bool) {
	var other affiliateRebateLogOther
	if err := common.UnmarshalJsonStr(log.Other, &other); err != nil {
		return nil, false
	}
	if other.Source != affiliateRebateSettlementSource || other.WalletRebateLogVersion != affiliateRebateWalletLogVersion ||
		other.RedeemerID <= 0 || other.RedeemerUsername == "" || other.SourceQuota <= 0 || other.RebateQuota <= 0 ||
		other.BalanceBeforeQuota < 0 || log.Quota != other.RebateQuota {
		return nil, false
	}
	maxInt := int(^uint(0) >> 1)
	if other.BalanceBeforeQuota > maxInt-other.RebateQuota ||
		other.BalanceAfterQuota != other.BalanceBeforeQuota+other.RebateQuota {
		return nil, false
	}
	return &AffiliateRebateLog{
		ID:                 log.Id,
		CreatedAt:          log.CreatedAt,
		RedeemerID:         other.RedeemerID,
		RedeemerUsername:   other.RedeemerUsername,
		SourceQuota:        other.SourceQuota,
		RebateQuota:        other.RebateQuota,
		BalanceBeforeQuota: other.BalanceBeforeQuota,
		BalanceAfterQuota:  other.BalanceAfterQuota,
	}, true
}

// GetUserAffiliateRebateLogs returns only cashback logs owned by userId that
// carry the versioned, per-record balance snapshot. Older logs remain hidden.
func GetUserAffiliateRebateLogs(userId int, startIdx int, num int) ([]*AffiliateRebateLog, int64, error) {
	if userId <= 0 || startIdx < 0 || num <= 0 {
		return nil, 0, common.NewMessage("Invalid pagination parameters")
	}
	marker := "%wallet_rebate_log_version%"
	tx := LOG_DB.Model(&Log{}).
		Where("user_id = ? AND type = ? AND other LIKE ?", userId, LogTypeTopup, marker)
	order := "created_at desc, id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("")
	}
	entries := make([]*AffiliateRebateLog, 0, num)
	var total int64
	rows, err := tx.Select([]string{"id", "created_at", "quota", "other"}).Order(order).Rows()
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var log Log
		if err := LOG_DB.ScanRows(rows, &log); err != nil {
			return nil, 0, err
		}
		entry, ok := affiliateRebateLogFromLog(&log)
		if !ok {
			continue
		}
		if total >= int64(startIdx) && len(entries) < num {
			entries = append(entries, entry)
		}
		total++
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return entries, total, nil
}
