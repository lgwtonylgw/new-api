package model

import (
	"fmt"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPricingImageEndpointUsesBoundPluginProtocol(t *testing.T) {
	registry := jsplugin.NewRegistry()
	_, err := registry.Register(`
export const meta = {apiVersion:1,key:"catalog-image",name:"Image",version:"1.0.0",author:{name:"Test"},models:["opaque-renderer"],upstreams:["new_api"],fetchMode:"per_task",protocols:["openai_image"]};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/images"};}
export function parseSubmitResponse(){return {taskId:"vendor"};}
export function buildQueryRequest(){return {url:"https://provider.example"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export const protocols = {openai_image:{decodeRequest:function(ctx){return {kind:"submit",model:ctx.model,requestBody:ctx.body.value};},render:function(){return {data:[]};}}};
`, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, registry.Unregister("catalog-image")) })
	for _, tc := range []struct {
		name        string
		channelType int
		pluginKey   string
		wantImage   bool
		wantChat    bool
	}{
		{name: "bound image plugin", channelType: constant.ChannelTypeTaskPlugin, pluginKey: "catalog-image", wantImage: true},
		{name: "unbound image plugin", channelType: constant.ChannelTypeTaskPlugin},
		{name: "different plugin", channelType: constant.ChannelTypeTaskPlugin, pluginKey: "other"},
		{name: "extended gateway", channelType: constant.ChannelTypeNewAPI, pluginKey: "catalog-image", wantImage: true, wantChat: true},
		{name: "ordinary gateway", channelType: constant.ChannelTypeNewAPI, wantChat: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := map[int]dto.ChannelSettings{1: {TaskPluginKey: tc.pluginKey}}
			endpoints := getPricingEndpointTypesForAbility(AbilityWithChannel{ChannelType: tc.channelType, Ability: Ability{Model: "opaque-renderer", ChannelId: 1}}, nil, settings, registry.Generation())
			assert.Equal(t, tc.wantImage, slices.Contains(endpoints, constant.EndpointTypeImageGeneration))
			assert.Equal(t, tc.wantChat, slices.Contains(endpoints, constant.EndpointTypeOpenAI))
		})
	}
}

func resetPricingEndpointTestTables(t *testing.T) {
	t.Helper()
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	require.NoError(t, DB.AutoMigrate(&Channel{}, &Ability{}, &Model{}, &Vendor{}))
	for _, table := range []string{"abilities", "channels", "models", "vendors"} {
		require.NoError(t, DB.Exec("DELETE FROM "+table).Error)
	}
	InitChannelCache()
	InvalidatePricingCache()
	t.Cleanup(func() {
		for _, table := range []string{"abilities", "channels", "models", "vendors"} {
			require.NoError(t, DB.Exec("DELETE FROM "+table).Error)
		}
		InitChannelCache()
		InvalidatePricingCache()
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
	})
}

func insertPricingEndpointChannel(t *testing.T, channelID int, channelType int, settings dto.ChannelOtherSettings) {
	t.Helper()
	channel := &Channel{
		Id:     channelID,
		Type:   channelType,
		Key:    fmt.Sprintf("key-%d", channelID),
		Status: common.ChannelStatusEnabled,
		Name:   fmt.Sprintf("channel-%d", channelID),
	}
	if settings.AdvancedCustom != nil {
		channel.SetOtherSettings(settings)
	}
	require.NoError(t, DB.Create(channel).Error)
}

func insertPricingEndpointAbility(t *testing.T, channelID int, modelName string) {
	t.Helper()
	require.NoError(t, DB.Create(&Ability{
		Group:     "default",
		Model:     modelName,
		ChannelId: channelID,
		Enabled:   true,
	}).Error)
}

func pricingEndpointAdvancedCustomConfig(routes ...dto.AdvancedCustomRoute) dto.ChannelOtherSettings {
	return dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{
			Routes: routes,
		},
	}
}

func pricingEndpointTypesByModel(t *testing.T) map[string][]constant.EndpointType {
	t.Helper()
	InitChannelCache()
	return pricingEndpointTypesFromPricing(GetPricing())
}

func pricingEndpointTypesFromPricing(pricings []Pricing) map[string][]constant.EndpointType {
	byModel := make(map[string][]constant.EndpointType)
	for _, pricing := range pricings {
		byModel[pricing.ModelName] = pricing.SupportedEndpointTypes
	}
	return byModel
}

func TestPricingCatalogRefreshPreservesPublishedData(t *testing.T) {
	resetPricingEndpointTestTables(t)
	const (
		modelName   = "catalog-snapshot-model"
		endpoint    = "catalog-snapshot-endpoint"
		initialPath = "/v1/catalog/original"
		nextPath    = "/v1/catalog/updated"
	)
	vendor := Vendor{Name: "Original vendor"}
	require.NoError(t, DB.Create(&vendor).Error)
	meta := Model{
		ModelName: modelName, VendorID: vendor.Id, Status: 1,
		Endpoints: fmt.Sprintf("{%q:%q}", endpoint, initialPath),
	}
	require.NoError(t, DB.Create(&meta).Error)
	channel := Channel{
		Name: "catalog-snapshot-channel", Key: "fixture-key", Group: "default", Models: modelName,
		Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		OtherSettings: `{"upstream_credit_price_usd":0.14}`,
	}
	require.NoError(t, channel.Insert())
	prices, vendors, endpoints := GetPricingCatalog()
	assert.Equal(t, initialPath, endpoints[endpoint].Path)
	require.NotEmpty(t, vendors)
	assert.Equal(t, 0.14, GetGroupCreditPrices()["default"].MinUSD)

	require.NoError(t, DB.Model(&meta).Update("endpoints", fmt.Sprintf("{%q:%q}", endpoint, nextPath)).Error)
	require.NoError(t, DB.Model(&vendor).Update("name", "Updated vendor").Error)
	require.NoError(t, DB.Model(&channel).Update("settings", `{"upstream_credit_price_usd":0.18}`).Error)
	refreshed := make(chan map[string]PricingCreditRange, 1)
	go func() {
		InvalidatePricingCache()
		refreshed <- GetGroupCreditPrices()
	}()
	duringPrices, _, duringEndpoints := GetPricingCatalog()
	assert.Equal(t, 0.18, (<-refreshed)["default"].MinUSD)
	creditByPath := map[string]float64{initialPath: 0.14, nextPath: 0.18}
	duringPath := duringEndpoints[endpoint].Path
	assert.Contains(t, creditByPath, duringPath)
	assert.Equal(t, creditByPath[duringPath], pricingByModel(duringPrices)[modelName].UpstreamCreditPrices["default"].MinUSD)

	nextPrices, nextVendors, nextEndpoints := GetPricingCatalog()
	assert.Equal(t, nextPath, nextEndpoints[endpoint].Path)
	assert.Equal(t, initialPath, endpoints[endpoint].Path)
	assert.Contains(t, vendors, PricingVendor{ID: vendor.Id, Name: "Original vendor"})
	assert.Contains(t, nextVendors, PricingVendor{ID: vendor.Id, Name: "Updated vendor"})
	assert.Equal(t, 0.14, pricingByModel(prices)[modelName].UpstreamCreditPrices["default"].MinUSD)
	assert.Equal(t, 0.18, pricingByModel(nextPrices)[modelName].UpstreamCreditPrices["default"].MinUSD)
}

func TestPricingAdvancedCustomUsesConfiguredEndpointTypes(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 101, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
		},
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	insertPricingEndpointAbility(t, 101, "gemini-2.5-flash")
	insertPricingEndpointAbility(t, 101, "gpt-4o")

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, byModel["gemini-2.5-flash"])
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
	}, byModel["gpt-4o"])
}

func TestModelEndpointsStayWithinSelectedGroups(t *testing.T) {
	resetPricingEndpointTestTables(t)
	const modelName = "shared-playground-model"
	insertPricingEndpointChannel(t, 501, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{IncomingPath: "/v1/chat/completions", UpstreamPath: "/chat"},
	))
	insertPricingEndpointChannel(t, 502, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{IncomingPath: "/v1/images/generations", UpstreamPath: "/images"},
	))
	insertPricingEndpointChannel(t, 503, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	require.NoError(t, DB.Create(&[]Ability{
		{Group: "default", Model: modelName, ChannelId: 501, Enabled: true},
		{Group: "vip", Model: modelName, ChannelId: 502, Enabled: true},
		{Group: "default", Model: modelName, ChannelId: 502, Enabled: false},
		{Group: "default", Model: "catalog-image-alias", ChannelId: 503, Enabled: true},
	}).Error)
	require.NoError(t, DB.Create(&[]Model{
		{ModelName: modelName, Endpoints: `{"image-generation":"/v1/images/generations"}`, Status: 1, NameRule: NameRuleExact},
		{ModelName: "catalog-image-alias", Endpoints: `{"image-generation":"/v1/images/generations"}`, Status: 1, NameRule: NameRuleExact},
	}).Error)
	pricingEndpointTypesByModel(t)
	assert.ElementsMatch(t, []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeImageGeneration}, GetModelSupportEndpointTypes(modelName))
	for _, tc := range []struct {
		name   string
		groups []string
		want   []constant.EndpointType
	}{
		{name: "chat group", groups: []string{"default"}, want: []constant.EndpointType{constant.EndpointTypeOpenAI}},
		{name: "image group", groups: []string{"vip"}, want: []constant.EndpointType{constant.EndpointTypeImageGeneration}},
		{name: "auto group union", groups: []string{"vip", "default", "vip"}, want: []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAI}},
		{name: "unavailable group", groups: []string{"missing"}, want: []constant.EndpointType{}},
		{name: "no allowed groups", want: []constant.EndpointType{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, GetModelSupportEndpointTypesForGroups(modelName, tc.groups))
		})
	}
	assert.ElementsMatch(t, []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeImageGeneration}, GetModelSupportEndpointTypesForGroups("catalog-image-alias", []string{"default"}))
	assert.Empty(t, GetModelSupportEndpointTypesForGroups("catalog-image-alias", []string{"vip"}))
	channel, err := GetChannelById(501, true)
	require.NoError(t, err)
	channel.SetOtherSettings(pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{IncomingPath: "/v1/responses", UpstreamPath: "/responses"},
	))
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channel.Id).Update("settings", channel.OtherSettings).Error)
	InitChannelCache()
	GetPricing()
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIResponse}, GetModelSupportEndpointTypesForGroups(modelName, []string{"default"}))
}

func TestPricingModelMetadataEndpointsMergeWithAdvancedCustomInference(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 103, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	insertPricingEndpointAbility(t, 103, "gemini-2.5-flash")
	require.NoError(t, DB.Create(&Model{
		ModelName: "gemini-2.5-flash",
		Endpoints: `{
			"openai": "/v1/chat/completions"
		}`,
		Status:   1,
		NameRule: NameRuleExact,
	}).Error)

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeOpenAI,
	}, byModel["gemini-2.5-flash"])
}

func TestPricingModelMetadataEndpointsCanProvideEndpointWithoutChannelInference(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 104, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	insertPricingEndpointAbility(t, 104, "metadata-only-model")
	require.NoError(t, DB.Create(&Model{
		ModelName: "metadata-only-model",
		Endpoints: `{
			"openai": "/v1/chat/completions"
		}`,
		Status:   1,
		NameRule: NameRuleExact,
	}).Error)

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["metadata-only-model"])
}

func TestPricingAdvancedCustomMissingConfigFallsBackToChannelType(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 102, constant.ChannelTypeAdvancedCustom, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 102, "gpt-4o")

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["gpt-4o"])
}

func TestPricingNativeChannelEndpointTypesUnchanged(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 201, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointChannel(t, 202, constant.ChannelTypeGemini, dto.ChannelOtherSettings{})
	insertPricingEndpointChannel(t, 203, constant.ChannelTypeAnthropic, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 201, "gpt-4o")
	insertPricingEndpointAbility(t, 202, "gemini-2.5-flash")
	insertPricingEndpointAbility(t, 203, "claude-3-5-sonnet")

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["gpt-4o"])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeGemini, constant.EndpointTypeOpenAI}, byModel["gemini-2.5-flash"])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeAnthropic, constant.EndpointTypeOpenAI}, byModel["claude-3-5-sonnet"])
}

func TestPlaygroundImageModelEndpointsDoNotInheritCompatibleChat(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 211, constant.ChannelTypeNewAPI, dto.ChannelOtherSettings{})
	insertPricingEndpointChannel(t, 212, constant.ChannelTypeSub2API, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 211, "gpt-image-2")
	insertPricingEndpointAbility(t, 212, "gpt-image-1.5")
	require.NoError(t, DB.Create(&Model{
		ModelName: "gpt-image-2",
		Endpoints: `{"openai":"/v1/chat/completions"}`,
		Status:    1,
		NameRule:  NameRuleExact,
	}).Error)

	GetPricing()
	for _, name := range []string{"gpt-image-2", "gpt-image-1.5"} {
		assert.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration},
			GetModelSupportEndpointTypesForGroups(name, []string{"default"}))
	}
}

func TestInitChannelCacheInvalidatesPricingCache(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 301, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
		},
	))
	insertPricingEndpointAbility(t, 301, "gemini-3.5-flash")
	InitChannelCache()

	initial := pricingEndpointTypesByModel(t)
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, initial["gemini-3.5-flash"])

	var channel Channel
	require.NoError(t, DB.First(&channel, "id = ?", 301).Error)
	channel.SetOtherSettings(pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
		},
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 301).Update("settings", channel.OtherSettings).Error)
	InitChannelCache()

	updated := pricingEndpointTypesByModel(t)
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, updated["gemini-3.5-flash"])
}

func TestInitChannelCacheInvalidatesStartupPricingBuiltBeforeChannelCache(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 302, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
		},
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	insertPricingEndpointAbility(t, 302, "gemini-3.5-flash")

	staleByModel := pricingEndpointTypesFromPricing(GetPricing())
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, staleByModel["gemini-3.5-flash"])

	InitChannelCache()

	rebuiltByModel := pricingEndpointTypesFromPricing(GetPricing())
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, rebuiltByModel["gemini-3.5-flash"])
}

func TestCacheUpdateChannelSyncsAdvancedCustomConfig(t *testing.T) {
	resetPricingEndpointTestTables(t)

	channel := &Channel{
		Id:     401,
		Type:   constant.ChannelTypeAdvancedCustom,
		Key:    "key-401",
		Status: common.ChannelStatusEnabled,
		Name:   "channel-401",
	}
	channel.SetOtherSettings(pricingEndpointAdvancedCustomConfig(dto.AdvancedCustomRoute{
		IncomingPath: "/v1/responses",
		UpstreamPath: "/v1beta/models/{model}:generateContent",
		Converter:    "openai_responses_to_gemini_generate_content",
	}))
	CacheUpdateChannel(channel)

	require.NotNil(t, channel2advancedCustomConfig[401])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIResponse}, channel2advancedCustomConfig[401].SupportedEndpointTypesForModel("gemini-3.5-flash"))

	channel.SetOtherSettings(pricingEndpointAdvancedCustomConfig(dto.AdvancedCustomRoute{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
	}))
	CacheUpdateChannel(channel)

	require.NotNil(t, channel2advancedCustomConfig[401])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, channel2advancedCustomConfig[401].SupportedEndpointTypesForModel("gemini-3.5-flash"))

	channel.Type = constant.ChannelTypeOpenAI
	CacheUpdateChannel(channel)

	assert.Nil(t, channel2advancedCustomConfig[401])
}
