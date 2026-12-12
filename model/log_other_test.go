package model

import (
	"math"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpstreamCostObservation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		frames   []string
		stream   bool
		expected *float64
	}{
		{name: "absent", frames: []string{`{"usage":{"total_tokens":5}}`}},
		{name: "chat USD total", frames: []string{`{"usage":{"cost":0.03}}`}, expected: common.GetPointer(0.03)},
		{name: "explicit zero", frames: []string{`{"usage":{"cost":0}}`}, expected: common.GetPointer(0.0)},
		{name: "numeric string", frames: []string{`{"usage":{"cost":"0.03"}}`}, expected: common.GetPointer(0.03)},
		{name: "explicit USD", frames: []string{`{"cost_usd":0.03}`}, expected: common.GetPointer(0.03)},
		{name: "responses total", frames: []string{`{"type":"response.completed","response":{"usage":{"cost":0.03}}}`}, stream: true, expected: common.GetPointer(0.03)},
		{name: "Claude initial usage", frames: []string{`{"type":"message_start","message":{"usage":{"cost":0.03}}}`}, stream: true, expected: common.GetPointer(0.03)},
		{name: "repeated snapshots replace", frames: []string{`{"usage":{"cost":0.01}}`, `{"usage":{"cost":0.03}}`, `{"usage":{"cost":0.03}}`, `{}`}, stream: true, expected: common.GetPointer(0.03)},
		{name: "later zero replaces", frames: []string{`{"usage":{"cost":0.03}}`, `{"usage":{"cost":0}}`}, stream: true, expected: common.GetPointer(0.0)},
		{name: "missing unit", frames: []string{`{"credits":30,"cost":30}`}},
		{name: "negative", frames: []string{`{"usage":{"cost":-0.03}}`}},
		{name: "invalid scalar types", frames: []string{`{"usage":{"cost":true}}`, `{"usage":{"cost":null}}`, `{"usage":{"cost":{}}}`, `{"usage":{"cost":[]}}`}},
		{name: "nonfinite", frames: []string{`{"usage":{"cost":1e999}}`, `{"usage":{"cost":"NaN"}}`, `{"usage":{"cost":"Infinity"}}`}},
		{name: "malformed JSON", frames: []string{`{"usage":{"cost":0.03},`}},
		{name: "tool argument event", frames: []string{`{"type":"response.function_call_arguments.delta","usage":{"cost":100}}`}, stream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{}
			for _, frame := range tc.frames {
				if tc.stream {
					info.ObserveUpstreamCost(frame, true)
				} else {
					info.ObserveUpstreamCostJSON([]byte(frame))
				}
			}
			assert.Equal(t, tc.expected, info.UpstreamCostUSD)
		})
	}

	t.Run("channel retry resets cost", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{}
		info.ObserveUpstreamCostJSON([]byte(`{"usage":{"cost":0.03}}`))
		require.NotNil(t, info.UpstreamCostUSD)
		info.InitChannelMeta(c)
		assert.Nil(t, info.UpstreamCostUSD)
	})
}

func TestUpstreamCostLossAndLogVisibility(t *testing.T) {
	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })
	for _, tc := range []struct {
		name                 string
		cost                 float64
		quota                int
		loss                 float64
		subscriptionConsumed *int
	}{
		{name: "loss", cost: 0.03, quota: 5000, loss: 0.02},
		{name: "break even", cost: 0.1, quota: 50000},
		{name: "profitable", cost: 0.01, quota: 10000},
		{name: "zero cost", cost: 0, quota: 10000},
		{name: "free user request", cost: 0.03, quota: 0, loss: 0.03},
		{name: "subscription charge", cost: 0.03, quota: 5000, loss: 0.005, subscriptionConsumed: common.GetPointer(12500)},
		{name: "subscription explicit zero", cost: 0.03, quota: 5000, loss: 0.03, subscriptionConsumed: common.GetPointer(0)},
		{name: "small positive cost", cost: 1e-20, quota: 0, loss: 1e-20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := NewLogOther()
			other.SetPublic("model_price", 0.1)
			if tc.subscriptionConsumed != nil {
				other.SetPublic("billing_source", "subscription")
				other.SetPublic("subscription_consumed", *tc.subscriptionConsumed)
			}
			other.SetAdmin("upstream_cost_usd", tc.cost)
			other.setUpstreamLoss(tc.quota)
			assert.Equal(t, tc.loss, other.adminInfo["upstream_loss_usd"])

			stored := other.JSONString()
			userLogs := []*Log{{Other: stored}}
			formatUserLogs(userLogs, 0)
			assert.NotContains(t, userLogs[0].Other, "upstream_cost_usd")
			assert.NotContains(t, userLogs[0].Other, "upstream_loss_usd")
			assert.Contains(t, userLogs[0].Other, "model_price")
			for _, format := range []func([]*Log){FormatAdminLogs, FormatRootLogs} {
				logs := []*Log{{Other: stored}}
				format(logs)
				assert.JSONEq(t, stored, logs[0].Other)
			}
		})
	}
	for _, cost := range []any{nil, -1.0, math.NaN(), math.Inf(1)} {
		other := NewLogOther()
		if cost != nil {
			other.SetAdmin("upstream_cost_usd", cost)
		}
		other.setUpstreamLoss(5000)
		assert.NotContains(t, other.adminInfo, "upstream_loss_usd")
	}
}

func TestLogOtherScopesAndMerges(t *testing.T) {
	var other LogOther

	assert.True(t, other.SetPublic("request_path", "/v1/chat/completions"))
	other.MergePublic(map[string]any{
		"zero": 0,
	})
	assert.True(t, other.SetAdmin("use_channel", []string{"channel-a"}))
	other.MergeAdmin(map[string]any{
		"rejected": false,
	})
	assert.True(t, other.SetRoot("upstream_request_id", "upstream-private"))
	other.MergeRoot(map[string]any{
		"generation": 0,
	})
	assert.True(t, other.SetAudit("method", "POST"))
	other.MergeAudit(map[string]any{
		"success": false,
	})

	require.JSONEq(t, `{
		"request_path": "/v1/chat/completions",
		"zero": 0,
		"admin_info": {
			"use_channel": ["channel-a"],
			"rejected": false
		},
		"root_info": {
			"upstream_request_id": "upstream-private",
			"generation": 0
		},
		"audit_info": {
			"method": "POST",
			"success": false
		}
	}`, other.JSONString())
}

func TestLogOtherRejectsSensitivePublicFields(t *testing.T) {
	other := NewLogOther()

	for _, key := range []string{
		"admin_info",
		"root_info",
		"audit_info",
		"channel_id",
		"channel_name",
		"channel_type",
		"reject_reason",
	} {
		assert.False(t, other.SetPublic(key, "must-not-leak"), key)
	}
	other.MergePublic(map[string]any{
		"request_path": "/v1/responses",
		"channel_name": "still-must-not-leak",
		"admin_info":   map[string]any{"secret": true},
	})

	require.JSONEq(t, `{"request_path":"/v1/responses"}`, other.JSONString())
	require.JSONEq(t, `{}`, NewLogOther().JSONString())
}

func TestLogOtherJSONStringDoesNotMutateReceiver(t *testing.T) {
	other := NewLogOther()
	require.True(t, other.SetPublic("request_path", "/v1/chat/completions"))
	require.True(t, other.SetAdmin("rejected", false))

	before := other.Snapshot()
	first := other.JSONString()
	after := other.Snapshot()
	second := other.JSONString()

	require.Equal(t, before, after)
	require.Equal(t, first, second)
}
