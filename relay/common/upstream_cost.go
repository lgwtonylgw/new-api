package common

import (
	"math"

	"github.com/tidwall/gjson"
)

func (info *RelayInfo) ObserveUpstreamCostJSON(payload []byte) {
	info.ObserveUpstreamCost(string(payload), false)
}

// ObserveUpstreamCost reads reported USD totals before protocol conversion.
// Repeated stream snapshots replace the total. Missing fields preserve it.
func (info *RelayInfo) ObserveUpstreamCost(payload string, stream bool) {
	if info == nil {
		return
	}
	if stream {
		switch gjson.Get(payload, "type").String() {
		case "", "usage", "message_start", "message_delta", "message_stop",
			"response.completed", "response.done", "response.incomplete", "response.failed",
			"response.cancelled", "response.canceled", "image_generation.completed", "image_edit.completed":
		default:
			return
		}
	}
	// usage.cost follows OpenRouter's USD contract. Explicit cost_usd fields
	// are also accepted. Credits and unqualified top-level costs have no unit contract.
	for _, path := range []string{
		"usage.cost_usd", "response.usage.cost_usd", "message.usage.cost_usd",
		"cost_usd", "response.cost_usd",
		"usage.cost", "response.usage.cost", "message.usage.cost",
	} {
		value := gjson.Get(payload, path)
		if value.Type == gjson.String && gjson.Valid(value.Str) {
			value = gjson.Parse(value.Str)
		}
		if value.Type != gjson.Number || value.Num < 0 || math.IsNaN(value.Num) || math.IsInf(value.Num, 0) {
			continue
		}
		if !gjson.Valid(payload) {
			return
		}
		cost := value.Num
		info.UpstreamCostUSD = &cost
		return
	}
}
