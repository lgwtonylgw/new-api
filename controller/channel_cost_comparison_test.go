package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChannelCostComparisonUsesMeasuredCharges(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	user := model.User{Username: "cost-comparison", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(&user).Error)
	service.InitHttpClient()

	const modelName = "gpt-4.1"
	settings := model_setting.GetGlobalSettings()
	originalPolicy := settings.ChatCompletionsToResponsesPolicy
	originalPassThrough := settings.PassThroughRequestEnabled
	settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{}
	settings.PassThroughRequestEnabled = false
	t.Cleanup(func() {
		settings.ChatCompletionsToResponsesPolicy = originalPolicy
		settings.PassThroughRequestEnabled = originalPassThrough
	})
	var sentMu sync.Mutex
	sent := map[string][]string{"Bearer test-usage": nil, "Bearer test-credit": nil}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sentMu.Lock()
		defer sentMu.Unlock()
		key := r.Header.Get("Authorization")
		assert.Contains(t, sent, key)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/usage" {
			assert.Equal(t, "Bearer test-usage", key)
			count := len(sent[key])
			fmt.Fprintf(w, `{"usage":{"total":{"requests":%d,"actual_cost":%.2f,"cost":500}}}`, count, 10+float64(count)*0.03)
			return
		}
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sent[key] = append(sent[key], string(body))
		assert.Equal(t, modelName, gjson.GetBytes(body, "model").String())
		switch r.URL.Path {
		case "/v1/responses":
			assert.EqualValues(t, 512, gjson.GetBytes(body, "max_output_tokens").Int())
			_, _ = io.WriteString(w, `{"id":"resp_test","object":"response","model":"gpt-4.1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":120,"output_tokens":1,"total_tokens":121,"credit":2}}`)
			return
		case "/v1/messages":
			_, _ = io.WriteString(w, `{"id":"msg_test","type":"message","role":"assistant","model":"gpt-4.1","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":1,"cache_read_input_tokens":120}}`)
			return
		}
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		assert.EqualValues(t, 512, gjson.GetBytes(body, "max_tokens").Int())
		messages := gjson.GetBytes(body, "messages").Array()
		if !assert.NotEmpty(t, messages) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		answer := strings.TrimSuffix(strings.TrimPrefix(messages[len(messages)-1].Get("content").String(), "Reply with the single word "), ".")
		if len(answer) > 10 {
			answer = "READY"
		}
		fmt.Fprintf(w, `{"id":"test","model":"%s","choices":[{"index":0,"message":{"role":"assistant","content":"%s"},"finish_reason":"stop"}],"usage":{"prompt_tokens":120,"completion_tokens":1,"total_tokens":121,"credit":2,"prompt_tokens_details":{"cached_tokens":18,"cache_write_tokens":12}}}`, modelName, answer)
	}))
	defer upstream.Close()

	channels := [2]*model.Channel{
		{Id: 1, Type: constant.ChannelTypeSub2API, BaseURL: &upstream.URL, Key: "test-usage", Models: modelName, Name: "A"},
		{Id: 2, Type: constant.ChannelTypeSub2API, BaseURL: &upstream.URL, Key: "test-credit", Models: modelName, Name: "B"},
	}
	config := channelCostTaskPayload{
		UserID: user.Id,
		channelCostConfig: channelCostConfig{
			Channels: [2]channelCostSide{
				{ChannelID: 1, Source: costSourceUsage, USDPerUnit: 0.5},
				{ChannelID: 2, Source: costSourceCredits, USDPerUnit: 0.04},
			},
			Model: modelName, Endpoint: constant.EndpointTypeOpenAI, Rounds: 1,
			StopAtUSD: 1, DedicatedKeys: true,
		},
	}
	report := runChannelCostComparison(t.Context(), channels, config, "fixture", func(int, int) {})
	require.Empty(t, report.StopReason)
	require.Len(t, report.Samples, 8)
	sentMu.Lock()
	usageBodies, creditBodies := sent["Bearer test-usage"], sent["Bearer test-credit"]
	assert.Equal(t, usageBodies[0], creditBodies[0])
	var cachePrefixes [2]string
	for turn := 1; turn < 4; turn++ {
		prefixA := gjson.Get(usageBodies[turn], "messages.0.content").String()
		prefixB := gjson.Get(creditBodies[turn], "messages.0.content").String()
		assert.NotEqual(t, prefixA, prefixB)
		if turn == 1 {
			cachePrefixes = [2]string{prefixA, prefixB}
		} else {
			assert.Equal(t, cachePrefixes, [2]string{prefixA, prefixB})
		}
		assert.Equal(t, report.Samples[turn*2].RequestFingerprint, report.Samples[turn*2+1].RequestFingerprint)
	}
	sentMu.Unlock()
	for _, sample := range report.Samples {
		require.NotNil(t, sample.CostUSD)
		assert.True(t, sample.Verified, "%+v", sample)
		assert.Equal(t, modelName, sample.ReturnedModel)
		assert.Equal(t, 18, sample.CacheReadTokens)
		assert.Equal(t, 12, sample.CacheWriteTokens)
		if sample.ChannelID == 1 {
			assert.InDelta(t, 0.015, *sample.CostUSD, 1e-10)
		} else {
			assert.InDelta(t, 0.08, *sample.CostUSD, 1e-10)
		}
	}
	var consumptionLogs int64
	require.NoError(t, db.Model(&model.Log{}).Count(&consumptionLogs).Error)
	assert.Zero(t, consumptionLogs)

	config.StopAtUSD = 0.01
	stopped := runChannelCostComparison(t.Context(), channels, config, "threshold", func(int, int) {})
	assert.Equal(t, "cost_limit", stopped.StopReason)
	assert.Len(t, stopped.Samples, 1)

	config.StopAtUSD = 1
	config.Channels[0] = channelCostSide{ChannelID: 1, Source: costSourceGroupRatio, GroupRates: &channelCostRates{
		Ratio: common.GetPointer(0.6), Input: common.GetPointer(2.0), Output: common.GetPointer(8.0),
		CacheRead: common.GetPointer(0.5), CacheWrite: common.GetPointer(3.0),
	}}
	report = runChannelCostComparison(t.Context(), channels, config, "group-ratio", func(int, int) {})
	require.Empty(t, report.StopReason)
	require.Len(t, report.Samples, 8)
	for _, sample := range report.Samples {
		require.NotNil(t, sample.CostUSD)
		if sample.ChannelID == 1 {
			assert.Nil(t, sample.RawUnits)
			assert.InDelta(t, 0.0001398, *sample.CostUSD, 1e-10)
		} else {
			assert.InDelta(t, 0.08, *sample.CostUSD, 1e-10)
		}
	}

	short := channelCostCases("regression", 1, 0)[0]
	sample, _, stop := runChannelCostSample(t.Context(), channels[0], config, short, 1, 0, channelCostCounter{})
	require.Empty(t, stop)
	require.NotEmpty(t, sample.RequestFingerprint)
	channels[0].ParamOverride = common.GetPointer(`{"temperature":0.25}`)
	overridden, _, stop := runChannelCostSample(t.Context(), channels[0], config, short, 1, 0, channelCostCounter{})
	require.Empty(t, stop)
	assert.NotEqual(t, sample.RequestFingerprint, overridden.RequestFingerprint)
	channels[0].ParamOverride = nil

	channels[0].SetSetting(dto.ChannelSettings{SystemPrompt: "Use the configured channel policy."})
	prompted, _, stop := runChannelCostSample(t.Context(), channels[0], config, short, 1, 0, channelCostCounter{})
	require.Empty(t, stop)
	assert.NotEqual(t, sample.RequestFingerprint, prompted.RequestFingerprint)
	sentMu.Lock()
	chatBody := sent["Bearer test-usage"][len(sent["Bearer test-usage"])-1]
	sentMu.Unlock()
	assert.Equal(t, "Use the configured channel policy.", gjson.Get(chatBody, "messages.0.content").String())
	channels[0].SetSetting(dto.ChannelSettings{})

	channels[0].HeaderOverride = common.GetPointer(`{"Authorization":"Bearer test-credit"}`)
	rejected, _, stop := runChannelCostSample(t.Context(), channels[0], config, short, 1, 0, channelCostCounter{})
	assert.Equal(t, "credentials_changed", stop)
	assert.Empty(t, rejected.RequestFingerprint)
	channels[0].HeaderOverride = common.GetPointer(`{"Authorization":"Bearer {api_key}"}`)
	alias, _, stop := runChannelCostSample(t.Context(), channels[0], config, short, 1, 0, channelCostCounter{})
	require.Empty(t, stop)
	assert.Equal(t, sample.RequestFingerprint, alias.RequestFingerprint)
	channels[0].HeaderOverride = nil

	settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{
		Enabled: true, ChannelIDs: []int{channels[0].Id}, ModelPatterns: []string{`^gpt-4\.1$`},
	}
	converted, _, stop := runChannelCostSample(t.Context(), channels[0], config, short, 1, 0, channelCostCounter{})
	require.Empty(t, stop)
	assert.True(t, converted.Verified)
	assert.NotEqual(t, sample.RequestFingerprint, converted.RequestFingerprint)
	require.NotNil(t, converted.RequestProfile)
	assert.Equal(t, "/v1/responses", converted.RequestProfile.Endpoint)
	assert.EqualValues(t, 512, converted.RequestProfile.MaxOutput)
	settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{}

	config.Endpoint = constant.EndpointTypeAnthropic
	channels[0].SetSetting(dto.ChannelSettings{SystemPrompt: "Use the configured Messages policy."})
	cached, _, stop := runChannelCostSample(t.Context(), channels[0], config, short, 1, 0, channelCostCounter{})
	require.Empty(t, stop)
	assert.True(t, cached.Verified)
	assert.Zero(t, cached.InputTokens)
	assert.Equal(t, 120, cached.CacheReadTokens)
	require.NotNil(t, cached.CostUSD)
	assert.InDelta(t, 0.0000408, *cached.CostUSD, 1e-10)
	sentMu.Lock()
	messagesBody := sent["Bearer test-usage"][len(sent["Bearer test-usage"])-1]
	sentMu.Unlock()
	assert.Equal(t, "Use the configured Messages policy.", gjson.Get(messagesBody, "system").String())
}

func TestChannelCostComparisonPreflightsBothChannels(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	user := model.User{Username: "cost-preflight", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(&user).Error)
	service.InitHttpClient()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("preflight reached the upstream: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer upstream.Close()

	const modelName = "gpt-4.1"
	config := channelCostTaskPayload{
		UserID: user.Id,
		channelCostConfig: channelCostConfig{
			Channels: [2]channelCostSide{
				{ChannelID: 1, Source: costSourceCredits, USDPerUnit: 1},
				{ChannelID: 2, Source: costSourceCredits, USDPerUnit: 1},
			},
			Model: modelName, Rounds: 1, StopAtUSD: 1, DedicatedKeys: true,
		},
	}
	first := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, BaseURL: &upstream.URL, Key: "first", Models: modelName}
	for _, tc := range []struct {
		name          string
		endpoint      constant.EndpointType
		channelType   int
		paramOverride string
		modelMapping  string
		stop          string
	}{
		{name: "Codex drops output cap", endpoint: constant.EndpointTypeOpenAIResponse, channelType: constant.ChannelTypeCodex, stop: "request_unbounded"},
		{name: "Chat web search override", endpoint: constant.EndpointTypeOpenAI, channelType: constant.ChannelTypeOpenAI, paramOverride: `{"web_search_options":{}}`, stop: "request_uses_tools"},
		{name: "vendor search override", endpoint: constant.EndpointTypeOpenAI, channelType: constant.ChannelTypeOpenAI, paramOverride: `{"enable_search":true}`, stop: "request_uses_tools"},
		{name: "mapped search model", endpoint: constant.EndpointTypeOpenAI, channelType: constant.ChannelTypeOpenAI, modelMapping: `{"gpt-4.1":"gpt-4o-search-preview"}`, stop: "request_uses_tools"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config.Endpoint = tc.endpoint
			second := &model.Channel{
				Id: 2, Type: tc.channelType, BaseURL: &upstream.URL, Key: "second", Models: modelName,
				ParamOverride: &tc.paramOverride, ModelMapping: &tc.modelMapping,
			}
			report := runChannelCostComparison(t.Context(), [2]*model.Channel{first, second}, config, "preflight", func(int, int) {})
			assert.Equal(t, tc.stop, report.StopReason)
			require.Len(t, report.Samples, 1)
			assert.Equal(t, second.Id, report.Samples[0].ChannelID)
			assert.Nil(t, report.Samples[0].CostUSD)
		})
	}
}

func TestChannelCostComparisonAnthropicGroupEstimate(t *testing.T) {
	cost, ok := estimateChannelGroupCost(channelCostRates{
		Ratio: common.GetPointer(0.6), Input: common.GetPointer(2.0), Output: common.GetPointer(8.0),
		CacheRead: common.GetPointer(0.0), CacheWrite: common.GetPointer(3.0),
	}, dto.Usage{}, channelCostSample{
		InputTokens: 120, OutputTokens: 1, CacheReadTokens: 18, CacheWriteTokens: 12,
	}, true)
	require.True(t, ok)
	assert.Equal(t, "0.0001704", cost.String())
}

func TestChannelCostComparisonRejectsUnattributedCharges(t *testing.T) {
	initialRequests := int64(100)
	initialCost := decimal.RequireFromString("12.05")
	before := channelCostCounter{Requests: &initialRequests, ActualCost: &initialCost}
	for _, tc := range []struct {
		name         string
		requests     int64
		cost         string
		matched      bool
		contaminated bool
	}{
		{name: "not settled yet", requests: 100, cost: "12.05"},
		{name: "explicit free request", requests: 101, cost: "12.05", matched: true},
		{name: "concurrent traffic", requests: 102, cost: "12.07", contaminated: true},
		{name: "unrelated balance adjustment", requests: 100, cost: "12.06", contaminated: true},
		{name: "upstream counter reset", requests: 1, cost: "0.01", contaminated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cost := decimal.RequireFromString(tc.cost)
			_, matched, contaminated := channelCostDelta(before, channelCostCounter{Requests: &tc.requests, ActualCost: &cost})
			assert.Equal(t, tc.matched, matched)
			assert.Equal(t, tc.contaminated, contaminated)
		})
	}
}
