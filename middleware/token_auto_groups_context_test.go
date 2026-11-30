package middleware

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTokenAutoGroupsContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	return ctx
}

func TestSetupContextForTokenPreservesCustomAutoGroupsOrder(t *testing.T) {
	ctx := newTokenAutoGroupsContext()
	token := &model.Token{Id: 1, UserId: 2, AutoGroups: `["vip","default"]`}

	require.NoError(t, SetupContextForToken(ctx, token))
	value, ok := common.GetContextKey(ctx, constant.ContextKeyTokenAutoGroups)
	require.True(t, ok)
	assert.Equal(t, []string{"vip", "default"}, value)
}

func TestSetupContextForTokenTreatsStoredEmptyArrayAsInheritance(t *testing.T) {
	ctx := newTokenAutoGroupsContext()
	token := &model.Token{Id: 1, UserId: 2, AutoGroups: `[]`}

	require.NoError(t, SetupContextForToken(ctx, token))
	_, ok := common.GetContextKey(ctx, constant.ContextKeyTokenAutoGroups)
	assert.False(t, ok)
}

func TestSetupContextForTokenMalformedAutoGroupsFailsClosed(t *testing.T) {
	ctx := newTokenAutoGroupsContext()
	token := &model.Token{Id: 1, UserId: 2, AutoGroups: `not-json`}

	require.NoError(t, SetupContextForToken(ctx, token))
	value, ok := common.GetContextKey(ctx, constant.ContextKeyTokenAutoGroups)
	require.True(t, ok)
	assert.Equal(t, []string{}, value)
}

func TestSetupContextForTokenAutoGroupTiming(t *testing.T) {
	for _, test := range []struct {
		name     string
		timeout  int
		affinity int
		valid    bool
		retry    bool
	}{
		{name: "legacy zero", valid: true},
		{name: "legacy retry enabled", valid: true, retry: true},
		{name: "enabled", timeout: 60, affinity: 300, valid: true},
		{name: "minimum", timeout: 1, affinity: 1, valid: true},
		{name: "maximum", timeout: 3600, affinity: 86400, valid: true},
		{name: "missing timeout", affinity: 300},
		{name: "missing affinity", timeout: 60},
		{name: "negative timeout", timeout: -1, affinity: 300},
		{name: "large timeout", timeout: 3601, affinity: 300},
		{name: "negative affinity", timeout: 60, affinity: -1},
		{name: "large affinity", timeout: 60, affinity: 86401},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := newTokenAutoGroupsContext()
			token := &model.Token{Id: 1, UserId: 2, Group: "auto", AutoGroupTimeoutSeconds: test.timeout, AutoGroupAffinitySeconds: test.affinity, CrossGroupRetry: test.retry}
			err := SetupContextForToken(ctx, token)
			if !test.valid {
				require.Error(t, err)
				assert.True(t, ctx.IsAborted(), "an invalid stored policy must not fall back to legacy Auto")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.timeout, common.GetContextKeyInt(ctx, constant.ContextKeyTokenAutoGroupTimeoutSeconds))
			assert.Equal(t, test.affinity, common.GetContextKeyInt(ctx, constant.ContextKeyTokenAutoGroupAffinitySeconds))
			assert.Equal(t, test.retry || test.timeout > 0, common.GetContextKeyBool(ctx, constant.ContextKeyTokenCrossGroupRetry))
		})
	}
}
