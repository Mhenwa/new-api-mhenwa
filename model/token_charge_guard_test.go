package model

import (
	"fmt"
	"math"
	"os"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTokenChargeGuardCacheBranchUsesIndependentWindowAndAND(t *testing.T) {
	token := newChargeGuardTestToken(t)
	token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold = 2, 0, 100
	token.ChargeGuardCacheEnabled = true
	token.ChargeGuardCacheWindow, token.ChargeGuardCacheMax, token.ChargeGuardCacheThreshold = 2, 0, 50
	require.NoError(t, token.Update())
	snapshot, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)

	cacheHit := 60.0
	tripped, err := RecordTokenCharge(token.Id, snapshot.Epoch, "cost-only", 101, &cacheHit)
	require.NoError(t, err)
	assert.False(t, tripped, "the cost branch alone must not trip while the cache branch is below its count")

	cacheHit = 49
	tripped, err = RecordTokenCharge(token.Id, snapshot.Epoch, "both", 101, &cacheHit)
	require.NoError(t, err)
	assert.True(t, tripped, "both enabled branches must satisfy their thresholds before tripping")
	var stored Token
	require.NoError(t, DB.First(&stored, token.Id).Error)
	assert.Equal(t, common.TokenStatusDisabled, stored.Status)
}

func TestTokenChargeGuardCacheBranchCanRunAloneAndSkipsMissingRates(t *testing.T) {
	token := newChargeGuardTestToken(t)
	token.ChargeGuardCostDisabled = true
	token.ChargeGuardCacheEnabled = true
	token.ChargeGuardCacheWindow, token.ChargeGuardCacheMax, token.ChargeGuardCacheThreshold = 2, 0, 50
	require.NoError(t, token.Update())
	snapshot, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)

	tripped, err := RecordTokenCharge(token.Id, snapshot.Epoch, "missing", 0)
	require.NoError(t, err)
	assert.False(t, tripped, "a missing cache rate is not a zero-percent observation")
	hit := 49.0
	tripped, err = RecordTokenCharge(token.Id, snapshot.Epoch, "low", 0, &hit)
	require.NoError(t, err)
	assert.True(t, tripped)
	var stored Token
	require.NoError(t, DB.First(&stored, token.Id).Error)
	var events []tokenCacheGuardEvent
	require.NoError(t, common.UnmarshalJsonStr(stored.ChargeGuardCacheState, &events))
	assert.Len(t, events, 1)
}

func TestTokenChargeGuardIndependentWindowsRetainKnownCacheObservations(t *testing.T) {
	token := newChargeGuardTestToken(t)
	token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold = 1, 0, 100
	token.ChargeGuardCacheEnabled = true
	token.ChargeGuardCacheWindow, token.ChargeGuardCacheMax, token.ChargeGuardCacheThreshold = 3, 1, 50
	require.NoError(t, token.Update())
	epoch := token.ChargeGuardEpoch
	low, high := 20.0, 80.0
	for _, item := range []struct {
		id    string
		quota int
		rate  *float64
	}{
		{"low-cache-cheap", 0, &low},
		{"high-cache-expensive", 101, &high},
		{"missing-cheap-1", 0, nil},
		{"missing-cheap-2", 0, nil},
		{"missing-cheap-3", 0, nil},
		{"second-low-cheap", 0, &low},
	} {
		tripped, err := RecordTokenCharge(token.Id, epoch, item.id, item.quota, item.rate)
		require.NoError(t, err)
		assert.False(t, tripped, "both independent branch conditions must hold at the same time")
	}
	tripped, err := RecordTokenCharge(token.Id, epoch, "last-expensive", 101)
	require.NoError(t, err)
	assert.True(t, tripped, "unknown usage did not advance the known-cache window")
}

func TestTokenChargeGuardPolicyChangesResetBothWindowsAndFenceOldCompletions(t *testing.T) {
	token := newChargeGuardTestToken(t)
	token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold = 3, 2, 100
	token.ChargeGuardCacheEnabled = true
	token.ChargeGuardCacheWindow, token.ChargeGuardCacheMax, token.ChargeGuardCacheThreshold = 3, 2, 50
	require.NoError(t, token.Update())
	oldEpoch := token.ChargeGuardEpoch
	low := 0.0
	_, err := RecordTokenCharge(token.Id, oldEpoch, "before-change", 101, &low)
	require.NoError(t, err)
	token.ChargeGuardCacheThreshold = 60
	require.NoError(t, token.Update())
	stored, err := GetTokenById(token.Id)
	require.NoError(t, err)
	assert.Empty(t, stored.ChargeGuardState)
	assert.Empty(t, stored.ChargeGuardCacheState)
	assert.Greater(t, stored.ChargeGuardEpoch, oldEpoch)
	tripped, err := RecordTokenCharge(token.Id, oldEpoch, "late-before-change", 101, &low)
	require.NoError(t, err)
	assert.False(t, tripped)
	stored, err = GetTokenById(token.Id)
	require.NoError(t, err)
	assert.Empty(t, stored.ChargeGuardState)
	assert.Empty(t, stored.ChargeGuardCacheState)
}

func TestTokenChargeGuardCacheThresholdBoundaries(t *testing.T) {
	token := newChargeGuardTestToken(t)
	token.ChargeGuardCostDisabled = true
	token.ChargeGuardCacheEnabled = true
	token.ChargeGuardCacheWindow, token.ChargeGuardCacheMax, token.ChargeGuardCacheThreshold = 2, 0, 0
	require.NoError(t, token.Update())
	snapshot, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	zero := 0.0
	tripped, err := RecordTokenCharge(token.Id, snapshot.Epoch, "zero-boundary", 0, &zero)
	require.NoError(t, err)
	assert.False(t, tripped, "a rate equal to the threshold does not count as below threshold")
	invalid := math.NaN()
	_, err = RecordTokenCharge(token.Id, snapshot.Epoch, "nan", 0, &invalid)
	assert.Error(t, err)
	invalid = math.Inf(1)
	_, err = RecordTokenCharge(token.Id, snapshot.Epoch, "inf", 0, &invalid)
	assert.Error(t, err)
	invalid = math.Inf(-1)
	_, err = RecordTokenCharge(token.Id, snapshot.Epoch, "negative-inf", 0, &invalid)
	assert.Error(t, err)

	token.ChargeGuardCacheThreshold = 100
	require.NoError(t, token.ValidateChargeGuard(), "zero and one hundred are valid configured boundaries")
	require.NoError(t, token.Update())
	snapshot, err = GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	fullHit := 100.0
	tripped, err = RecordTokenCharge(token.Id, snapshot.Epoch, "full-hit", 0, &fullHit)
	require.NoError(t, err)
	assert.False(t, tripped, "a rate equal to the threshold does not count as below threshold")
	hit := 99.999
	tripped, err = RecordTokenCharge(token.Id, snapshot.Epoch, "high-boundary", 0, &hit)
	require.NoError(t, err)
	assert.True(t, tripped)
	token.ChargeGuardCacheThreshold = math.NaN()
	assert.Error(t, token.ValidateChargeGuard())
	token.ChargeGuardCacheThreshold = math.Inf(1)
	assert.Error(t, token.ValidateChargeGuard())
	token.ChargeGuardCacheThreshold = -0.01
	assert.Error(t, token.ValidateChargeGuard())
	token.ChargeGuardCacheThreshold = 100.01
	assert.Error(t, token.ValidateChargeGuard())
}

func newChargeGuardTestToken(t *testing.T) Token {
	t.Helper()
	truncateTables(t)
	token := Token{UserId: 71, Key: "charge-guard-" + t.Name(), Name: "guard", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, token.Insert())
	return token
}
func TestTokenChargeGuardStrictThresholdAndCount(t *testing.T) {
	token := newChargeGuardTestToken(t)
	snapshot, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	assert.False(t, snapshot.Disabled)
	assert.Equal(t, 10, snapshot.Window)
	assert.Equal(t, 4, snapshot.Max)
	assert.Equal(t, 750000, snapshot.Threshold)
	assert.False(t, snapshot.CostDisabled)
	assert.False(t, snapshot.CacheEnabled)
	assert.Equal(t, DefaultChargeGuardCacheWindow, snapshot.CacheWindow)
	assert.Equal(t, DefaultChargeGuardCacheMax, snapshot.CacheMax)
	assert.Equal(t, float64(DefaultChargeGuardCacheThreshold), snapshot.CacheThreshold)
	for i, quota := range []int{750000, 750001, 750001, 750001, 750001} {
		tripped, err := RecordTokenCharge(token.Id, snapshot.Epoch, fmt.Sprint(i), quota)
		require.NoError(t, err)
		assert.False(t, tripped, "equal threshold and exactly k expensive requests must not trip")
	}
	tripped, err := RecordTokenCharge(token.Id, snapshot.Epoch, "fifth-expensive", 750001)
	require.NoError(t, err)
	assert.True(t, tripped)
	stored, err := GetTokenById(token.Id)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusDisabled, stored.Status)
	assert.True(t, stored.ChargeGuardTripped)
	token.Status = common.TokenStatusExpired
	require.NoError(t, token.SelectUpdate())
	stored, err = GetTokenById(token.Id)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusDisabled, stored.Status, "stale expiry observations cannot overwrite a charge trip")
	_, err = ValidateUserToken(token.Key)
	assert.ErrorIs(t, err, ErrTokenChargeGuard)
}

func TestTokenChargeGuardUsesSlidingWindowAndAbsoluteRequestCharge(t *testing.T) {
	token := newChargeGuardTestToken(t)
	token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold = 3, 1, 100
	require.NoError(t, token.Update())
	snapshot, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	for _, item := range []struct {
		id    string
		quota int
	}{{"old", 101}, {"free-1", 0}, {"free-2", 0}, {"new", 101}, {"new", 102}} {
		tripped, err := RecordTokenCharge(token.Id, snapshot.Epoch, item.id, item.quota)
		require.NoError(t, err)
		assert.False(t, tripped)
	}
	tripped, err := RecordTokenCharge(token.Id, snapshot.Epoch, "second-new", 101)
	require.NoError(t, err)
	assert.True(t, tripped)
}

func TestTokenChargeGuardDisabledAndResetIgnoreOldCompletion(t *testing.T) {
	token := newChargeGuardTestToken(t)
	token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold = 2, 0, 100
	require.NoError(t, token.Update())
	old, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	tripped, err := RecordTokenCharge(token.Id, old.Epoch, "expensive", 101)
	require.NoError(t, err)
	require.True(t, tripped)
	token.Status = common.TokenStatusEnabled
	token.ChargeGuardReset = true
	require.NoError(t, token.Update())
	current, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	assert.Greater(t, current.Epoch, old.Epoch)
	assert.False(t, current.Tripped)
	assert.Empty(t, func() string {
		stored, loadErr := GetTokenById(token.Id)
		require.NoError(t, loadErr)
		return stored.ChargeGuardCacheState
	}(), "re-enabling resets the independent cache window")
	tripped, err = RecordTokenCharge(token.Id, old.Epoch, "late-old", 1000)
	require.NoError(t, err)
	assert.False(t, tripped)
	token.ChargeGuardDisabled = true
	token.ChargeGuardCacheEnabled = true
	require.NoError(t, token.Update())
	current, err = GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	tripped, err = RecordTokenCharge(token.Id, current.Epoch, "disabled-expensive", 1000)
	require.NoError(t, err)
	assert.False(t, tripped)
}

func TestTokenChargeGuardConcurrentRecordsAreNotLost(t *testing.T) {
	token := newChargeGuardTestToken(t)
	token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold = 20, 19, 100
	require.NoError(t, token.Update())
	snapshot, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	var workers sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		workers.Go(func() { _, err := RecordTokenCharge(token.Id, snapshot.Epoch, fmt.Sprint(i), 101); errs <- err })
	}
	workers.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	current, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	assert.True(t, current.Tripped)
}

func TestTokenChargeGuardTripDoesNotDiscardCachedQuotaDeltas(t *testing.T) {
	token := newChargeGuardTestToken(t)
	token.UnlimitedQuota, token.RemainQuota = false, 1000
	token.ChargeGuardWindow, token.ChargeGuardMax, token.ChargeGuardThreshold = 2, 0, 100
	require.NoError(t, token.Update())
	useUserCacheMiniRedis(t)
	require.NoError(t, cacheSetTokenForTest(token))
	reserved, err := cacheTryReserveTokenQuota(token.Id, token.Key, 400)
	require.NoError(t, err)
	require.Equal(t, cacheQuotaOK, reserved)
	tripped, err := RecordTokenCharge(token.Id, token.ChargeGuardEpoch, "expensive", 101)
	require.NoError(t, err)
	require.True(t, tripped)
	_, err = ValidateUserToken(token.Key)
	assert.ErrorIs(t, err, ErrTokenChargeGuard, "cached enabled status must not bypass the durable trip")
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, 600, cached.RemainQuota)
	assert.Equal(t, 400, cached.UsedQuota)
	token.Status, token.ChargeGuardReset = common.TokenStatusEnabled, true
	require.NoError(t, token.Update())
	remain, err := common.RDB.HGet(t.Context(), getTokenCacheKey(token.Key), "RemainQuota").Int()
	require.NoError(t, err)
	used, err := common.RDB.HGet(t.Context(), getTokenCacheKey(token.Key), "UsedQuota").Int()
	require.NoError(t, err)
	assert.Equal(t, 600, remain, "metadata reset preserves unpersisted cached reservations")
	assert.Equal(t, 400, used)
}

func TestTokenChargeGuardStatusOnlyResetPreservesNewerBalancesAndPolicy(t *testing.T) {
	token := newChargeGuardTestToken(t)
	tripped, err := RecordTokenCharge(token.Id, token.ChargeGuardEpoch, "initial", 800000)
	require.NoError(t, err)
	assert.False(t, tripped)
	require.NoError(t, DB.Model(&Token{}).Where("id = ?", token.Id).Updates(map[string]any{"status": common.TokenStatusDisabled, "charge_guard_tripped": true}).Error)
	stale, err := GetTokenById(token.Id)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&Token{}).Where("id = ?", token.Id).Updates(map[string]any{"remain_quota": 600, "used_quota": 400, "charge_guard_threshold": 900000}).Error)
	stale.Status, stale.ChargeGuardReset, stale.ChargeGuardStatusOnly = common.TokenStatusEnabled, true, true
	require.NoError(t, stale.Update())
	current, err := GetTokenById(token.Id)
	require.NoError(t, err)
	assert.Equal(t, 600, current.RemainQuota)
	assert.Equal(t, 400, current.UsedQuota)
	assert.Equal(t, 900000, current.ChargeGuardThreshold)
	assert.False(t, current.ChargeGuardCacheEnabled)
	guard, err := GetTokenChargeGuard(token.Id)
	require.NoError(t, err)
	assert.Equal(t, DefaultChargeGuardCacheWindow, guard.CacheWindow)
	assert.False(t, current.ChargeGuardTripped)
	assert.Equal(t, common.TokenStatusEnabled, current.Status)
}

// The immediate pre-feature token shape deliberately omits the guard columns.
type tokenBeforeChargeGuard struct {
	Id                       int    `gorm:"primaryKey"`
	UserId                   int    `gorm:"index"`
	Key                      string `gorm:"type:varchar(128);uniqueIndex"`
	Status                   int    `gorm:"default:1"`
	Name                     string `gorm:"index"`
	CreatedTime              int64  `gorm:"bigint"`
	AccessedTime             int64  `gorm:"bigint"`
	ExpiredTime              int64  `gorm:"bigint;default:-1"`
	RemainQuota              int    `gorm:"default:0"`
	UnlimitedQuota           bool
	ModelLimitsEnabled       bool
	ModelLimits              string  `gorm:"type:text"`
	AllowIps                 *string `gorm:"default:''"`
	UsedQuota                int     `gorm:"default:0"`
	Group                    string  `gorm:"default:''"`
	CrossGroupRetry          bool
	AutoGroups               string         `gorm:"type:text"`
	AutoGroupTimeoutSeconds  int            `gorm:"default:0"`
	AutoGroupAffinitySeconds int            `gorm:"default:0"`
	DeletedAt                gorm.DeletedAt `gorm:"index"`
	AllowUserQuotaQuery      bool
}

func (tokenBeforeChargeGuard) TableName() string { return "tokens" }

// The released monetary monitor schema, immediately before cache monitoring.
type tokenBeforeCacheGuard struct {
	Id                       int    `gorm:"primaryKey"`
	UserId                   int    `gorm:"index"`
	Key                      string `gorm:"type:varchar(128);uniqueIndex"`
	Status                   int    `gorm:"default:1"`
	Name                     string `gorm:"index"`
	CreatedTime              int64  `gorm:"bigint"`
	AccessedTime             int64  `gorm:"bigint"`
	ExpiredTime              int64  `gorm:"bigint;default:-1"`
	RemainQuota              int    `gorm:"default:0"`
	UnlimitedQuota           bool
	ModelLimitsEnabled       bool
	ModelLimits              string  `gorm:"type:text"`
	AllowIps                 *string `gorm:"default:''"`
	UsedQuota                int     `gorm:"default:0"`
	Group                    string  `gorm:"default:''"`
	CrossGroupRetry          bool
	AutoGroups               string         `gorm:"type:text"`
	AutoGroupTimeoutSeconds  int            `gorm:"default:0"`
	AutoGroupAffinitySeconds int            `gorm:"default:0"`
	DeletedAt                gorm.DeletedAt `gorm:"index"`
	AllowUserQuotaQuery      bool
	ChargeGuardDisabled      bool   `gorm:"default:false"`
	ChargeGuardWindow        int    `gorm:"default:0"`
	ChargeGuardMax           int    `gorm:"default:0"`
	ChargeGuardThreshold     int    `gorm:"default:0"`
	ChargeGuardTripped       bool   `gorm:"default:false"`
	ChargeGuardEpoch         int64  `gorm:"default:0"`
	ChargeGuardState         string `gorm:"type:text"`
}

func (tokenBeforeCacheGuard) TableName() string { return "tokens" }

type midjourneyBeforeChargeGuard struct {
	Id          int    `json:"id"`
	Code        int    `json:"code"`
	UserId      int    `json:"user_id" gorm:"index"`
	Action      string `json:"action" gorm:"type:varchar(40);index"`
	MjId        string `json:"mj_id" gorm:"index"`
	Prompt      string `json:"prompt"`
	PromptEn    string `json:"prompt_en"`
	Description string `json:"description"`
	State       string `json:"state"`
	SubmitTime  int64  `json:"submit_time" gorm:"index"`
	StartTime   int64  `json:"start_time" gorm:"index"`
	FinishTime  int64  `json:"finish_time" gorm:"index"`
	ImageUrl    string `json:"image_url"`
	VideoUrl    string `json:"video_url"`
	VideoUrls   string `json:"video_urls"`
	Status      string `json:"status" gorm:"type:varchar(20);index"`
	Progress    string `json:"progress" gorm:"type:varchar(30);index"`
	FailReason  string `json:"fail_reason"`
	ChannelId   int    `json:"channel_id"`
	Quota       int    `json:"quota"`
	Buttons     string `json:"buttons"`
	Properties  string `json:"properties"`

	TokenId          int `json:"-" gorm:"default:0"`
	BillingChannelId int `json:"-" gorm:"default:0"`
}

func (midjourneyBeforeChargeGuard) TableName() string { return "midjourneys" }

func TestTokenChargeGuardDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(4)
			if db.Migrator().HasTable("tokens") || db.Migrator().HasTable("midjourneys") {
				require.NoError(t, sqlDB.Close())
				t.Skip("requires isolated database with no tokens or midjourneys table")
			}
			previousDB, previousType, previousRedis := DB, common.MainDatabaseType(), common.RedisEnabled
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			common.RedisEnabled = false
			initCol()
			t.Cleanup(func() {
				assert.NoError(t, db.Migrator().DropTable(&Token{}, &Midjourney{}))
				assert.NoError(t, sqlDB.Close())
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				common.RedisEnabled = previousRedis
				initCol()
			})
			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
				sqlDB.SetMaxOpenConns(1)
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("database version: %s", version)
			require.NoError(t, db.AutoMigrate(&tokenBeforeCacheGuard{}))
			old := tokenBeforeCacheGuard{
				UserId: 7, Key: "guard-migration", Name: "preserved", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 900, UsedQuota: 100, Group: "auto", AutoGroups: `["default"]`, AutoGroupTimeoutSeconds: 60, AutoGroupAffinitySeconds: 300,
				ChargeGuardWindow: 10, ChargeGuardMax: 4, ChargeGuardThreshold: 750000,
				ChargeGuardEpoch: 7, ChargeGuardState: `[{"id":"existing-charge","quota":12}]`,
			}
			require.NoError(t, db.Create(&old).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&Token{}))
			}
			stored, err := GetTokenById(old.Id)
			require.NoError(t, err)
			assert.Equal(t, 900, stored.RemainQuota)
			assert.Equal(t, 100, stored.UsedQuota)
			assert.Equal(t, old.AutoGroups, stored.AutoGroups)
			assert.Equal(t, 60, stored.AutoGroupTimeoutSeconds)
			assert.Equal(t, old.ChargeGuardState, stored.ChargeGuardState)
			assert.Equal(t, int64(7), stored.ChargeGuardEpoch)
			assert.True(t, db.Migrator().HasIndex(&Token{}, "UserId"))
			assert.True(t, db.Migrator().HasIndex(&Token{}, "Name"))
			guard, err := GetTokenChargeGuard(old.Id)
			require.NoError(t, err)
			assert.False(t, guard.Disabled)
			assert.Equal(t, 10, guard.Window)
			assert.Equal(t, 4, guard.Max)
			assert.Equal(t, 750000, guard.Threshold)
			assert.False(t, guard.CostDisabled)
			assert.False(t, guard.CacheEnabled)
			assert.Equal(t, DefaultChargeGuardCacheWindow, guard.CacheWindow)
			assert.Equal(t, DefaultChargeGuardCacheMax, guard.CacheMax)
			assert.Equal(t, float64(DefaultChargeGuardCacheThreshold), guard.CacheThreshold)
			require.Error(t, db.Session(&gorm.Session{Logger: db.Logger.LogMode(logger.Silent)}).Create(&Token{Key: old.Key}).Error)
			stored.ChargeGuardWindow, stored.ChargeGuardMax, stored.ChargeGuardThreshold = 10, 4, 100
			stored.ChargeGuardCacheEnabled = true
			stored.ChargeGuardCacheWindow, stored.ChargeGuardCacheMax, stored.ChargeGuardCacheThreshold = 10, 4, 50
			require.NoError(t, stored.Update())
			guard, err = GetTokenChargeGuard(old.Id)
			require.NoError(t, err)
			var workers sync.WaitGroup
			errs := make(chan error, 5)
			for i := range 5 {
				workers.Go(func() {
					low := 0.0
					_, err := RecordTokenCharge(old.Id, guard.Epoch, fmt.Sprintf("request-%d", i), 101, &low)
					errs <- err
				})
			}
			workers.Wait()
			close(errs)
			for err := range errs {
				require.NoError(t, err)
			}
			guard, err = GetTokenChargeGuard(old.Id)
			require.NoError(t, err)
			assert.True(t, guard.Tripped)
			require.NoError(t, db.AutoMigrate(&Token{}))
			stored, err = GetTokenById(old.Id)
			require.NoError(t, err)
			assert.Equal(t, 900, stored.RemainQuota)
			assert.Equal(t, 100, stored.UsedQuota)
			require.NoError(t, db.Migrator().DropTable(&Token{}))
			require.NoError(t, db.AutoMigrate(&Token{}))
			require.NoError(t, db.AutoMigrate(&Token{}))
			fresh := Token{UserId: 8, Key: "guard-fresh", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
			require.NoError(t, fresh.Insert())
			guard, err = GetTokenChargeGuard(fresh.Id)
			require.NoError(t, err)
			assert.False(t, guard.Disabled)
			assert.Equal(t, 10, guard.Window)
			fresh.ChargeGuardWindow, fresh.ChargeGuardMax, fresh.ChargeGuardThreshold = 1000, 999, common.MaxQuota
			require.NoError(t, fresh.Update())
			for i := range 1000 {
				tripped, err := RecordTokenCharge(fresh.Id, fresh.ChargeGuardEpoch, fmt.Sprintf("largest-window-%d", i), common.MaxQuota)
				require.NoError(t, err)
				require.False(t, tripped, "equal threshold is not an expensive charge")
			}
			largest, err := GetTokenById(fresh.Id)
			require.NoError(t, err)
			assert.Less(t, len(largest.ChargeGuardState), 65536, "maximum history fits MySQL TEXT without a dialect-specific type")
			var events []map[string]any
			require.NoError(t, common.UnmarshalJsonStr(largest.ChargeGuardState, &events))
			assert.Len(t, events, 1000)
			fresh.ChargeGuardCostDisabled = true
			fresh.ChargeGuardCacheEnabled = true
			fresh.ChargeGuardCacheWindow, fresh.ChargeGuardCacheMax, fresh.ChargeGuardCacheThreshold = 1000, 999, 0
			require.NoError(t, fresh.Update())
			cacheEpoch := fresh.ChargeGuardEpoch
			for i := range 1000 {
				hit := 0.0
				tripped, err := RecordTokenCharge(fresh.Id, cacheEpoch, fmt.Sprintf("largest-cache-window-%d", i), 0, &hit)
				require.NoError(t, err)
				require.False(t, tripped, "a cache rate equal to a zero threshold is not below threshold")
			}
			largest, err = GetTokenById(fresh.Id)
			require.NoError(t, err)
			assert.Less(t, len(largest.ChargeGuardCacheState), 65536, "maximum cache history fits MySQL TEXT")
			var cacheEvents []tokenCacheGuardEvent
			require.NoError(t, common.UnmarshalJsonStr(largest.ChargeGuardCacheState, &cacheEvents))
			assert.Len(t, cacheEvents, 1000)
			// Exercise the pre-feature Midjourney schema and preserve its
			// completed billing, credentials references and provider metadata.
			require.NoError(t, db.AutoMigrate(&midjourneyBeforeChargeGuard{}))
			legacyTask := midjourneyBeforeChargeGuard{UserId: 8, MjId: "mj-before-guard", Status: "SUCCESS", Progress: "100%", Quota: 123, TokenId: fresh.Id, BillingChannelId: 19, Properties: `{"provider":"preserved"}`}
			require.NoError(t, db.Create(&legacyTask).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&Midjourney{}))
			}
			var migratedTask Midjourney
			require.NoError(t, db.First(&migratedTask, legacyTask.Id).Error)
			assert.Equal(t, 123, migratedTask.Quota)
			assert.Equal(t, fresh.Id, migratedTask.TokenId)
			assert.Equal(t, 19, migratedTask.BillingChannelId)
			assert.Equal(t, legacyTask.Properties, migratedTask.Properties)
			assert.Nil(t, migratedTask.ChargeGuardEpoch)
			assert.False(t, migratedTask.ChargeGuardRecorded)
			require.NoError(t, db.Migrator().DropTable(&Midjourney{}))
			for range 2 {
				require.NoError(t, db.AutoMigrate(&Midjourney{}))
			}
			epoch := int64(0)
			freshTask := Midjourney{UserId: 8, MjId: "mj-after-guard", Status: "SUCCESS", Quota: 123, ChargeGuardEpoch: &epoch, ChargeGuardTokenId: fresh.Id, ChargeGuardBillingReady: true, ChargeGuardRecorded: true}
			require.NoError(t, db.Create(&freshTask).Error)
			var roundTripTask Midjourney
			require.NoError(t, db.First(&roundTripTask, freshTask.Id).Error)
			require.NotNil(t, roundTripTask.ChargeGuardEpoch)
			assert.Zero(t, *roundTripTask.ChargeGuardEpoch)
			assert.Equal(t, fresh.Id, roundTripTask.ChargeGuardTokenId)
			assert.True(t, roundTripTask.ChargeGuardBillingReady)
			assert.True(t, roundTripTask.ChargeGuardRecorded)
			fresh.ChargeGuardWindow, fresh.ChargeGuardMax, fresh.ChargeGuardThreshold = 1, 0, 1000
			require.NoError(t, fresh.Update())
			epoch = fresh.ChargeGuardEpoch
			roundTripTask.ChargeGuardEpoch, roundTripTask.ChargeGuardRecorded = &epoch, false
			require.NoError(t, db.Model(&Midjourney{}).Where("id = ?", freshTask.Id).Updates(map[string]any{"charge_guard_epoch": epoch, "charge_guard_recorded": false}).Error)
			require.NoError(t, roundTripTask.RecordFinalChargeGuard())
			_, err = RecordTokenCharge(fresh.Id, epoch, "newer-than-midjourney", 50)
			require.NoError(t, err)
			beforeReplay, err := GetTokenById(fresh.Id)
			require.NoError(t, err)
			roundTripTask.ChargeGuardRecorded = false // another poller's older snapshot
			require.NoError(t, roundTripTask.RecordFinalChargeGuard())
			afterReplay, err := GetTokenById(fresh.Id)
			require.NoError(t, err)
			assert.Equal(t, beforeReplay.ChargeGuardState, afterReplay.ChargeGuardState, "a concurrent recovery must not reinsert an evicted completed task")
			assert.Equal(t, beforeReplay.ChargeGuardCacheState, afterReplay.ChargeGuardCacheState, "a concurrent recovery must not reinsert cache history")

		})
	}
}
