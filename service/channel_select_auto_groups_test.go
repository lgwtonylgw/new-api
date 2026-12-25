package service

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	ps "github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelSelectAutoGroupsTest(t *testing.T) *gorm.DB {
	t.Helper()

	originalDB := model.DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalRetryTimes := common.RetryTimes
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	originalMaxTokenAutoGroups := setting.GetMaxTokenAutoGroups()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	model.DB = db
	common.MemoryCacheEnabled = true
	common.RetryTimes = 0

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":2}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))

	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.RetryTimes = originalRetryTimes
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMaxTokenAutoGroups)))

		if originalMemoryCacheEnabled && originalDB != nil &&
			originalDB.Migrator().HasTable(&model.Channel{}) && originalDB.Migrator().HasTable(&model.Ability{}) {
			model.InitChannelCache()
		}
		sqlDB, err := db.DB()
		if err == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	return db
}

func createChannelSelectAutoGroupsChannel(t *testing.T, db *gorm.DB, id int, group, modelName string) {
	t.Helper()
	priority := int64(0)
	weight := uint(100)
	require.NoError(t, db.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeOpenAI,
		Key:      fmt.Sprintf("key-%d", id),
		Status:   common.ChannelStatusEnabled,
		Name:     fmt.Sprintf("channel-%d", id),
		Weight:   &weight,
		Models:   modelName,
		Group:    group,
		Priority: &priority,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestPoolAlertInventoryTracksActualAutoGroups(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const name = "inventory-fallback"
	createChannelSelectAutoGroupsChannel(t, db, 6511, "vip", name)
	createChannelSelectAutoGroupsChannel(t, db, 6512, "default", name)
	model.InitChannelCache()
	original := ps.GetPerformanceSettingSnapshot()
	apply := func(cfg ps.PoolAlertSettings, token string) {
		data, err := common.Marshal(cfg)
		require.NoError(t, err)
		require.NoError(t, ps.UpdateFromMap(map[string]string{"pool_alerts": string(data), "monitor_telegram_bot_token": token}))
	}
	t.Cleanup(func() {
		apply(original.PoolAlerts, original.MonitorTelegramBotToken)
		watchedPools.mu.Lock()
		defer watchedPools.mu.Unlock()
		for k := range watchedPools.views {
			if k.Model == name {
				delete(watchedPools.views, k)
			}
		}
	})
	cfg := ps.DefaultPoolAlerts()
	cfg.Empty, cfg.Single = true, true
	apply(cfg, "")
	model.CacheUpdateChannelStatus(6511, common.ChannelStatusAutoDisabled)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	SetModelPoolRequest(c, true, false)
	ch, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: "auto", ModelName: name})
	require.NoError(t, err)
	require.Equal(t, "default", group)
	require.NotNil(t, ch)
	actual := c.MustGet(poolInventoryKey).(inventoryKey)
	primary := actual
	primary.Group = "vip"
	v := watchedPools.views[primary]
	require.NotNil(t, v)
	require.True(t, v.configured)
	require.Empty(t, v.candidates)
	require.Len(t, watchedPools.views[actual].candidates, 1)
	require.Nil(t, watchedPools.begin(actual, true, time.Now()))
	other := actual
	other.scope = `[{"Kind":"request_path","RequestPath":"/v1/messages"}]`
	require.NotNil(t, watchedPools.begin(other, true, time.Now()))
	model.CacheUpdateChannelStatus(6511, common.ChannelStatusEnabled)
	watchedPools.channelChanged(6511)
	restored := watchedPools.views[primary]
	require.Len(t, restored.candidates, 1)
	model.CacheUpdateChannelStatus(6511, common.ChannelStatusAutoDisabled)
	watchedPools.channelChanged(6511)
	watchedPools.publish(primary, restored, restored.candidates, nil)
	require.Empty(t, watchedPools.views[primary].candidates)
	require.True(t, watchedPools.views[primary].configured)
}

func TestPoolAffinityRetryKeepsActualGroup(t *testing.T) {
	t.Setenv("MODEL_POOL_GROUPS", "default")
	db := setupChannelSelectAutoGroupsTest(t)
	const name = "affinity-retry"
	createChannelSelectAutoGroupsChannel(t, db, 6411, "vip", name)
	createChannelSelectAutoGroupsChannel(t, db, 6412, "default", name)
	createChannelSelectAutoGroupsChannel(t, db, 6413, "default", name)
	model.InitChannelCache()
	rule := operation_setting.ChannelAffinityRule{
		Name: t.Name(), ModelRegex: []string{"^affinity-retry$"}, SessionMode: "prefer",
		KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}},
	}
	settings := operation_setting.GetChannelAffinitySetting()
	original := *settings
	t.Cleanup(func() { *settings = original })
	settings.Enabled, settings.Rules = true, []operation_setting.ChannelAffinityRule{rule}
	cache := getChannelAffinityCache()
	key := buildChannelAffinityCacheKeySuffix(rule, name, "auto", t.Name())
	require.NoError(t, cache.SetWithTTL(key, 6412, time.Minute))
	t.Cleanup(func() { _, _ = cache.DeleteMany([]string{key}) })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("X-Session", t.Name())
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	SetModelPoolRequest(c, true, false)
	param := &RetryParam{Ctx: c, TokenGroup: "auto", ModelName: name}
	first, group, selectErr := SelectChannelForRequest(c, name, param)
	require.Nil(t, selectErr)
	require.NotNil(t, first)
	require.Equal(t, 6412, first.Id)
	require.Equal(t, "default", group)
	assert.Equal(t, 1, common.GetContextKeyInt(c, constant.ContextKeyAutoGroupIndex))
	AppendUsedChannel(c, first.Id)
	param.IncreaseRetry()
	next, group, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, next)
	assert.Equal(t, 6413, next.Id)
	assert.Equal(t, "default", group)
	assert.Equal(t, group, common.GetContextKeyString(c, constant.ContextKeyAutoGroup))
}

func TestPoolRetryDoesNotCrossGroupWithoutAuthorization(t *testing.T) {
	t.Setenv("MODEL_POOL_GROUPS", "vip")
	db := setupChannelSelectAutoGroupsTest(t)
	const name = "same-model"
	createChannelSelectAutoGroupsChannel(t, db, 6401, "vip", name)
	createChannelSelectAutoGroupsChannel(t, db, 6402, "default", name)
	// The first route is also the highest priority static backup.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 6401).Updates(map[string]any{"group": "vip,default", "priority": 10}).Error)
	priority := int64(10)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: name, ChannelId: 6401, Enabled: true, Priority: &priority}).Error)
	model.InitChannelCache()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	SetModelPoolRequest(c, true, false)
	param := &RetryParam{Ctx: c, TokenGroup: "auto", ModelName: name}
	first, group, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, first)
	require.Equal(t, 6401, first.Id)
	require.Equal(t, "vip", group)
	AppendUsedChannel(c, first.Id)
	param.IncreaseRetry()
	next, _, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	assert.Nil(t, next)
	common.SetContextKey(c, constant.ContextKeyTokenCrossGroupRetry, true)
	next, group, err = CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, next)
	assert.Equal(t, "default", group)
	assert.Equal(t, 6402, next.Id)
}

func TestPoolGeminiStreamUsesRequestSemantics(t *testing.T) {
	t.Setenv("MODEL_POOL_GROUPS", "vip")
	for action, stream := range map[string]bool{"generateContent": false, "streamGenerateContent": true, "generateContent?alt=sse": true} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1beta/models/gemini:"+action, nil)
		c.Request.Header.Set("Content-Type", "application/json")
		SetModelPoolRequest(c, false, false)
		key, active := poolFor(c, "vip", "gemini")
		require.True(t, active)
		assert.Equal(t, stream, key.Stream, action)
	}
}

func TestPoolExcludesContinuationsAndImages(t *testing.T) {
	t.Setenv("MODEL_POOL_GROUPS", "vip")
	for _, path := range []string{"/v1/responses", "/v1/images/generations", "/v1/realtime"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", path, nil)
		c.Request.Header.Set("Content-Type", "application/json")
		SetModelPoolRequest(c, true, path == "/v1/responses")
		_, active := poolFor(c, "vip", "m")
		assert.False(t, active)
	}
}

func TestCacheGetRandomSatisfiedChannelUsesTokenAutoGroupsWhenGlobalAutoIsEmpty(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "auto-groups-runtime-model"
	createChannelSelectAutoGroupsChannel(t, db, 2101, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2102, "default", modelName)
	model.InitChannelCache()

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)

	retry := 0
	param := &RetryParam{
		Ctx:         ctx,
		TokenGroup:  "auto",
		ModelName:   modelName,
		RequestPath: "/v1/chat/completions",
		Retry:       &retry,
	}

	first, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, 2101, first.Id)
	assert.Equal(t, "vip", selectedGroup)
	assert.Equal(t, "vip", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
	assert.Empty(t, setting.GetAutoGroups(), "the selection must not depend on the global Auto list")

	param.IncreaseRetry()
	second, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.Equal(t, 2102, second.Id)
	assert.Equal(t, "default", selectedGroup)
	assert.Equal(t, "default", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
}
