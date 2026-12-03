package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAffiliateRebateLogTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previousLogDB := LOG_DB
	previousLogType := common.LogDatabaseType()
	LOG_DB = db
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.SetLogDatabaseType(previousLogType)
		assert.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&Log{}))
	return db
}

func TestGetUserAffiliateRebateLogsFiltersAndPaginates(t *testing.T) {
	db := setupAffiliateRebateLogTestDB(t)
	logs := []Log{
		{
			UserId: 1, CreatedAt: 100, Type: LogTypeTopup, Quota: 100,
			Other: `{"source":"approved_plan_settlement","wallet_rebate_log_version":1,"redeemer_id":21,"redeemer_username":"invitee-a","source_quota":1000,"rebate_quota":100,"balance_before_quota":500,"balance_after_quota":600,"plan_sha256":"must-not-be-returned"}`,
		},
		{
			UserId: 1, CreatedAt: 200, Type: LogTypeTopup, Quota: 200,
			Other: `{"source":"approved_plan_settlement","wallet_rebate_log_version":1,"redeemer_id":22,"redeemer_username":"invitee-b","source_quota":2000,"rebate_quota":200,"balance_before_quota":600,"balance_after_quota":800}`,
		},
		{
			UserId: 2, CreatedAt: 300, Type: LogTypeTopup, Quota: 100,
			Other: `{"source":"approved_plan_settlement","wallet_rebate_log_version":1,"redeemer_id":23,"redeemer_username":"other-user","source_quota":1000,"rebate_quota":100,"balance_before_quota":0,"balance_after_quota":100}`,
		},
		{
			UserId: 1, CreatedAt: 400, Type: LogTypeTopup,
			Other: `{"source":"approved_plan_settlement","redemption_id":4,"rebate_quota":100}`,
		},
		{
			UserId: 1, CreatedAt: 500, Type: LogTypeTopup,
			Other: `{"source":"other_source","wallet_rebate_log_version":1,"redeemer_id":24,"redeemer_username":"wrong-source","source_quota":1000,"rebate_quota":100,"balance_before_quota":0,"balance_after_quota":100}`,
		},
		{
			UserId: 1, CreatedAt: 600, Type: LogTypeTopup,
			Other: `{"source":"approved_plan_settlement","wallet_rebate_log_version":1,"redeemer_id":25,"redeemer_username":"bad-balance","source_quota":1000,"rebate_quota":100,"balance_before_quota":0,"balance_after_quota":999}`,
		},
		{
			UserId: 1, CreatedAt: 650, Type: LogTypeTopup, Quota: 99,
			Other: `{"source":"approved_plan_settlement","wallet_rebate_log_version":1,"redeemer_id":27,"redeemer_username":"bad-quota","source_quota":1000,"rebate_quota":100,"balance_before_quota":0,"balance_after_quota":100}`,
		},
		{
			UserId: 1, CreatedAt: 675, Type: LogTypeTopup, Quota: 100,
			Other: `{"source":"approved_plan_settlement","wallet_rebate_log_version":1,"redeemer_id":28,"redeemer_username":"negative-balance","source_quota":1000,"rebate_quota":100,"balance_before_quota":-1,"balance_after_quota":99}`,
		},
		{
			UserId: 1, CreatedAt: 700, Type: LogTypeConsume,
			Other: `{"source":"approved_plan_settlement","wallet_rebate_log_version":1,"redeemer_id":26,"redeemer_username":"wrong-type","source_quota":1000,"rebate_quota":100,"balance_before_quota":0,"balance_after_quota":100}`,
		},
	}
	require.NoError(t, db.Create(&logs).Error)

	page, total, err := GetUserAffiliateRebateLogs(1, 0, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	require.Len(t, page, 1)
	assert.Equal(t, logs[1].Id, page[0].ID)
	assert.Equal(t, int64(200), page[0].CreatedAt)
	assert.Equal(t, 22, page[0].RedeemerID)
	assert.Equal(t, "invitee-b", page[0].RedeemerUsername)
	assert.Equal(t, 2000, page[0].SourceQuota)
	assert.Equal(t, 200, page[0].RebateQuota)
	assert.Equal(t, 600, page[0].BalanceBeforeQuota)
	assert.Equal(t, 800, page[0].BalanceAfterQuota)

	encoded, err := common.Marshal(page[0])
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "plan_sha256")
	assert.NotContains(t, string(encoded), "other")

	secondPage, secondTotal, err := GetUserAffiliateRebateLogs(1, 1, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 2, secondTotal)
	require.Len(t, secondPage, 1)
	assert.Equal(t, logs[0].Id, secondPage[0].ID)

	otherUserPage, otherUserTotal, err := GetUserAffiliateRebateLogs(2, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 1, otherUserTotal)
	require.Len(t, otherUserPage, 1)
	assert.Equal(t, 23, otherUserPage[0].RedeemerID)
}

func TestGetUserAffiliateRebateLogsRejectsInvalidPagination(t *testing.T) {
	setupAffiliateRebateLogTestDB(t)
	for _, tc := range []struct {
		name     string
		userID   int
		startIdx int
		limit    int
	}{
		{name: "missing user", userID: 0, limit: 10},
		{name: "negative offset", userID: 1, startIdx: -1, limit: 10},
		{name: "zero limit", userID: 1, limit: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := GetUserAffiliateRebateLogs(tc.userID, tc.startIdx, tc.limit)
			assert.Error(t, err)
		})
	}
}
