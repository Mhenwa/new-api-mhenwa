package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The immediately preceding token schema includes ordered Auto groups but no
// timing columns, so upgrades must preserve its legacy routing policy.
type tokenBeforeAutoGroupTiming struct {
	Id                  int    `gorm:"primaryKey"`
	UserId              int    `gorm:"index"`
	Key                 string `gorm:"column:key;type:varchar(128);uniqueIndex"`
	Status              int    `gorm:"default:1"`
	Name                string `gorm:"index"`
	CreatedTime         int64  `gorm:"bigint"`
	AccessedTime        int64  `gorm:"bigint"`
	ExpiredTime         int64  `gorm:"bigint;default:-1"`
	RemainQuota         int    `gorm:"default:0"`
	UnlimitedQuota      bool
	ModelLimitsEnabled  bool
	ModelLimits         string  `gorm:"type:text"`
	AllowIps            *string `gorm:"default:''"`
	UsedQuota           int     `gorm:"default:0"`
	Group               string  `gorm:"default:''"`
	CrossGroupRetry     bool
	AutoGroups          string         `gorm:"type:text"`
	DeletedAt           gorm.DeletedAt `gorm:"index"`
	AllowUserQuotaQuery bool
}

func (tokenBeforeAutoGroupTiming) TableName() string {
	return "tokens"
}

func configureTokenAutoGroupsTest(t *testing.T, maxCount string, autoGroups string) {
	t.Helper()
	originalMax := setting.GetMaxTokenAutoGroups()
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups(maxCount))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(autoGroups))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(stringInt(originalMax)))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})
}

func stringInt(value int) string {
	return fmt.Sprintf("%d", value)
}

func setupTokenAutoGroupsControllerTest(t *testing.T) *model.User {
	t.Helper()
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	user := &model.User{
		Id:       101,
		Username: "token-auto-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	return user
}

func baseAutoTokenRequest(name string) map[string]any {
	return map[string]any{
		"name":              name,
		"expired_time":      -1,
		"remain_quota":      0,
		"unlimited_quota":   true,
		"group":             "auto",
		"cross_group_retry": true,
	}
}

func newTokenAutoGroupsAuthenticatedContext(t *testing.T, method string, target string, body any, userID int) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	ctx, recorder := newAuthenticatedContext(t, method, target, body, userID)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	return ctx, recorder
}

func TestAddTokenEmptyAutoGroupsInheritGlobalAuto(t *testing.T) {
	tests := []struct {
		name         string
		includeField bool
		value        any
	}{
		{name: "omitted"},
		{name: "null", includeField: true, value: nil},
		{name: "empty array", includeField: true, value: []string{}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			request := baseAutoTokenRequest("create-" + test.name)
			if test.includeField {
				request["auto_groups"] = test.value
			}

			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)

			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success, response.Message)
			var token model.Token
			require.NoError(t, model.DB.Where("name = ?", request["name"]).First(&token).Error)
			assert.Empty(t, token.AutoGroups)
			assert.True(t, token.CrossGroupRetry)
			assert.Zero(t, token.AutoGroupTimeoutSeconds)
			assert.Zero(t, token.AutoGroupAffinitySeconds)
			payload, err := common.Marshal(buildMaskedTokenResponse(&token))
			require.NoError(t, err)
			var responseData map[string]any
			require.NoError(t, common.Unmarshal(payload, &responseData))
			assert.Nil(t, responseData["auto_groups"])
		})
	}
}

func TestAddTokenPersistsOrderedAutoGroupsSnapshot(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	request := baseAutoTokenRequest("ordered-snapshot")
	request["auto_groups"] = []string{"vip", "default"}

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
	AddToken(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	var token model.Token
	require.NoError(t, model.DB.Where("name = ?", "ordered-snapshot").First(&token).Error)
	assert.JSONEq(t, `["vip","default"]`, token.AutoGroups)

	getCtx, getRecorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/"+stringInt(token.Id), nil, user.Id)
	getCtx.Params = append(getCtx.Params, gin.Param{Key: "id", Value: stringInt(token.Id)})
	GetToken(getCtx)
	getResponse := decodeAPIResponse(t, getRecorder)
	require.True(t, getResponse.Success)
	var data struct {
		AutoGroups []string `json:"auto_groups"`
	}
	require.NoError(t, common.Unmarshal(getResponse.Data, &data))
	assert.Equal(t, []string{"vip", "default"}, data.AutoGroups)
}

func TestUpdateTokenAutoGroupsTriStateAndNonAutoCleanup(t *testing.T) {
	tests := []struct {
		name               string
		includeField       bool
		value              any
		group              string
		expectedAutoGroups string
		expectedRetry      bool
	}{
		{name: "omitted preserves", group: "auto", expectedAutoGroups: `["vip","default"]`, expectedRetry: true},
		{name: "null inherits", includeField: true, value: nil, group: "auto", expectedRetry: true},
		{name: "empty inherits", includeField: true, value: []string{}, group: "auto", expectedRetry: true},
		{name: "non auto clears and disables retry", includeField: true, value: []string{"vip"}, group: "default"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			token := seedToken(t, model.DB, user.Id, "update-auto", "update-auto-key")
			token.Group = "auto"
			token.CrossGroupRetry = true
			require.NoError(t, token.SetAutoGroups([]string{"vip", "default"}))
			require.NoError(t, model.DB.Save(token).Error)

			request := baseAutoTokenRequest("updated-auto")
			request["id"] = token.Id
			request["status"] = common.TokenStatusEnabled
			request["group"] = test.group
			if test.includeField {
				request["auto_groups"] = test.value
			}
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/", request, user.Id)
			UpdateToken(ctx)
			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success, response.Message)

			var updated model.Token
			require.NoError(t, model.DB.First(&updated, token.Id).Error)
			if test.expectedAutoGroups == "" {
				assert.Empty(t, updated.AutoGroups)
			} else {
				assert.JSONEq(t, test.expectedAutoGroups, updated.AutoGroups)
			}
			assert.Equal(t, test.expectedRetry, updated.CrossGroupRetry)
		})
	}
}

func TestAddTokenRejectsInvalidAutoGroups(t *testing.T) {
	tests := []struct {
		name     string
		maxCount string
		groups   []string
	}{
		{name: "over limit", maxCount: "1", groups: []string{"default", "vip"}},
		{name: "duplicate", maxCount: "5", groups: []string{"default", "default"}},
		{name: "auto pseudo group", maxCount: "5", groups: []string{"auto"}},
		{name: "unavailable", maxCount: "5", groups: []string{"missing"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, test.maxCount, `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			request := baseAutoTokenRequest("invalid-" + test.name)
			request["auto_groups"] = test.groups

			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)

			response := decodeAPIResponse(t, recorder)
			assert.False(t, response.Success)
			var count int64
			require.NoError(t, model.DB.Model(&model.Token{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestGetTokenAutoGroupsReturnsFullFilteredGlobalOrderAndLimit(t *testing.T) {
	configureTokenAutoGroupsTest(t, "1", `["vip","missing","default"]`)
	user := setupTokenAutoGroupsControllerTest(t)

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/auto-groups", nil, user.Id)
	GetTokenAutoGroups(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var data struct {
		Groups   []string `json:"groups"`
		MaxCount int      `json:"max_count"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &data))
	assert.Equal(t, []string{"vip", "default"}, data.Groups)
	assert.Equal(t, 1, data.MaxCount)
}

func TestAddTokenAutoGroupTimingValidation(t *testing.T) {
	for _, test := range []struct {
		name     string
		timeout  int
		affinity int
		valid    bool
	}{
		{name: "legacy", valid: true},
		{name: "minimum", timeout: 1, affinity: 1, valid: true},
		{name: "maximum", timeout: 3600, affinity: 86400, valid: true},
		{name: "timeout missing", affinity: 300},
		{name: "affinity missing", timeout: 60},
		{name: "negative timeout", timeout: -1, affinity: 300},
		{name: "timeout over maximum", timeout: 3601, affinity: 300},
		{name: "negative affinity", timeout: 60, affinity: -1},
		{name: "affinity over maximum", timeout: 60, affinity: 86401},
	} {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			request := baseAutoTokenRequest("timing-" + test.name)
			request["cross_group_retry"] = false
			request["auto_group_timeout_seconds"] = test.timeout
			request["auto_group_affinity_seconds"] = test.affinity
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)
			response := decodeAPIResponse(t, recorder)
			require.Equal(t, test.valid, response.Success, response.Message)
			var tokens []model.Token
			require.NoError(t, model.DB.Find(&tokens).Error)
			if !test.valid {
				assert.Empty(t, tokens)
				return
			}
			require.Len(t, tokens, 1)
			assert.Equal(t, test.timeout, tokens[0].AutoGroupTimeoutSeconds)
			assert.Equal(t, test.affinity, tokens[0].AutoGroupAffinitySeconds)
			assert.Equal(t, test.timeout > 0, tokens[0].CrossGroupRetry)
		})
	}
}

func TestUpdateTokenAutoGroupTimingPreserveClearAndAudit(t *testing.T) {
	for _, test := range []struct {
		name     string
		group    string
		fields   map[string]any
		timeout  int
		affinity int
		retry    bool
		changed  []string
	}{
		{name: "omitted preserves", group: "auto", timeout: 60, affinity: 300, retry: true},
		{name: "partial preserves other value", group: "auto", fields: map[string]any{"auto_group_timeout_seconds": 120}, timeout: 120, affinity: 300, retry: true, changed: []string{"auto_group_timeout_seconds"}},
		{name: "explicit zero returns to legacy", group: "auto", fields: map[string]any{"auto_group_timeout_seconds": 0, "auto_group_affinity_seconds": 0}, changed: []string{"cross_group_retry", "auto_group_timeout_seconds", "auto_group_affinity_seconds"}},
		{name: "fixed group clears", group: "default", fields: map[string]any{"auto_group_timeout_seconds": 3601, "auto_group_affinity_seconds": -1}, changed: []string{"group", "cross_group_retry", "auto_groups", "auto_group_timeout_seconds", "auto_group_affinity_seconds"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			token := seedToken(t, model.DB, user.Id, "timed-token", "timed-token-key")
			token.Group, token.CrossGroupRetry, token.AutoGroups = "auto", true, `["vip","default"]`
			token.AutoGroupTimeoutSeconds, token.AutoGroupAffinitySeconds = 60, 300
			require.NoError(t, model.DB.Save(token).Error)
			request := baseAutoTokenRequest(token.Name)
			request["id"], request["group"], request["remain_quota"] = token.Id, test.group, token.RemainQuota
			request["allow_ips"] = ""
			request["cross_group_retry"] = false
			for key, value := range test.fields {
				request[key] = value
			}
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/", request, user.Id)
			UpdateToken(ctx)
			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success, response.Message)
			var updated model.Token
			require.NoError(t, model.DB.First(&updated, token.Id).Error)
			assert.Equal(t, test.timeout, updated.AutoGroupTimeoutSeconds)
			assert.Equal(t, test.affinity, updated.AutoGroupAffinitySeconds)
			assert.Equal(t, test.retry, updated.CrossGroupRetry)
			if test.group != "auto" {
				assert.Empty(t, updated.AutoGroups)
			}
			var data model.Token
			require.NoError(t, common.Unmarshal(response.Data, &data))
			assert.Equal(t, test.timeout, data.AutoGroupTimeoutSeconds)
			assert.Equal(t, test.affinity, data.AutoGroupAffinitySeconds)
			assert.Equal(t, token.GetMaskedKey(), data.Key)
			assert.ElementsMatch(t, test.changed, tokenAuditParams(ctx)["changed_fields"])
		})
	}
}

func TestAddTokenFixedGroupClearsAutoGroupTiming(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `[]`)
	user := setupTokenAutoGroupsControllerTest(t)
	request := baseAutoTokenRequest("fixed-clears-auto-policy")
	request["group"] = "default"
	request["auto_groups"] = []string{"missing"}
	request["auto_group_timeout_seconds"], request["auto_group_affinity_seconds"] = -1, 86401
	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
	AddToken(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var token model.Token
	require.NoError(t, model.DB.First(&token).Error)
	assert.Zero(t, token.AutoGroupTimeoutSeconds)
	assert.Zero(t, token.AutoGroupAffinitySeconds)
	assert.False(t, token.CrossGroupRetry)
	assert.Empty(t, token.AutoGroups)
}

func TestTokenAutoGroupTimingRejectsUnavailableGroupsAndPartialClear(t *testing.T) {
	for _, test := range []struct {
		name         string
		global       string
		groups       any
		includeGroup bool
		update       bool
		partialClear bool
	}{
		{name: "inheritance without available group", global: `["missing"]`},
		{name: "custom unauthorized", global: `["default"]`, groups: []string{"hidden"}, includeGroup: true},
		{name: "update revalidates inherited groups", global: `[]`, update: true},
		{name: "update revalidates retained custom groups", global: `["default"]`, update: true, includeGroup: true},
		{name: "one zero cannot disable policy", global: `["default"]`, update: true, partialClear: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", test.global)
			user := setupTokenAutoGroupsControllerTest(t)
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1,"hidden":1}`))
			request := baseAutoTokenRequest("unavailable-timing")
			request["auto_group_timeout_seconds"], request["auto_group_affinity_seconds"] = 60, 300
			if test.update {
				token := seedToken(t, model.DB, user.Id, "existing-timing", "existing-timing-key")
				token.Group = "auto"
				token.AutoGroupTimeoutSeconds, token.AutoGroupAffinitySeconds = 60, 300
				if test.includeGroup {
					token.AutoGroups = `["hidden"]`
				}
				require.NoError(t, model.DB.Save(token).Error)
				request["id"] = token.Id
				if test.partialClear {
					request["auto_group_timeout_seconds"] = 0
					delete(request, "auto_group_affinity_seconds")
				}
				ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/", request, user.Id)
				UpdateToken(ctx)
				assert.False(t, decodeAPIResponse(t, recorder).Success)
				var saved model.Token
				require.NoError(t, model.DB.First(&saved, token.Id).Error)
				assert.Equal(t, 60, saved.AutoGroupTimeoutSeconds)
				assert.Equal(t, 300, saved.AutoGroupAffinitySeconds)
				return
			}
			if test.includeGroup {
				request["auto_groups"] = test.groups
			}
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)
			assert.False(t, decodeAPIResponse(t, recorder).Success)
			var count int64
			require.NoError(t, model.DB.Model(&model.Token{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTokenAutoGroupTimingMigrationCompatibility(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, schema := range []string{"fresh", "upgrade"} {
			t.Run(dialect+"/"+schema, func(t *testing.T) {
				var db = openTokenControllerTestDB(t)
				if dialect != "sqlite" {
					env := "TEST_MYSQL_DSN"
					if dialect == "postgres" {
						env = "TEST_POSTGRES_DSN"
					}
					dsn := os.Getenv(env)
					if dsn == "" {
						t.Skipf("%s is not configured", env)
					}
					var managed *bool
					db, managed = openTokenControllerExternalDB(t, dialect, dsn)
					*managed = true
				}
				if schema == "fresh" {
					require.NoError(t, db.AutoMigrate(&model.Token{}))
				} else {
					require.NoError(t, db.AutoMigrate(&tokenBeforeAutoGroupTiming{}))
				}
				legacy := tokenBeforeAutoGroupTiming{
					UserId: 7, Name: "legacy-auto", Group: "auto", ExpiredTime: -1,
					Key: "legacy-auto-timing-fixture", AutoGroups: `["vip","default"]`,
				}
				require.NoError(t, db.Create(&legacy).Error)
				for range 2 {
					require.NoError(t, db.AutoMigrate(&model.Token{}))
				}
				for _, column := range []string{"auto_group_timeout_seconds", "auto_group_affinity_seconds"} {
					require.True(t, db.Migrator().HasColumn(&model.Token{}, column))
				}
				var migrated model.Token
				require.NoError(t, db.First(&migrated, legacy.Id).Error)
				assert.Zero(t, migrated.AutoGroupTimeoutSeconds)
				assert.Zero(t, migrated.AutoGroupAffinitySeconds)
				assert.False(t, migrated.CrossGroupRetry)
				assert.Equal(t, legacy.Key, migrated.Key)
				assert.Equal(t, legacy.AutoGroups, migrated.AutoGroups)
				migrated.AutoGroupTimeoutSeconds, migrated.AutoGroupAffinitySeconds = 60, 300
				require.NoError(t, migrated.Update())
				require.NoError(t, db.AutoMigrate(&model.Token{}))
				var reloaded model.Token
				require.NoError(t, db.First(&reloaded, migrated.Id).Error)
				assert.Equal(t, 60, reloaded.AutoGroupTimeoutSeconds)
				assert.Equal(t, 300, reloaded.AutoGroupAffinitySeconds)
				assert.Error(t, db.Session(&gorm.Session{Logger: db.Logger.LogMode(logger.Silent)}).Create(&model.Token{Key: legacy.Key}).Error, "key uniqueness survives repeated startup migrations")
			})
		}
	}
}
