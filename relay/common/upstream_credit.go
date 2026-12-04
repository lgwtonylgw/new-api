package common

import (
	"math"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

func (info *RelayInfo) SupportsUpstreamCreditBilling() bool {
	switch info.RelayFormat {
	case types.RelayFormatClaude, types.RelayFormatOpenAIResponses:
		return true
	case types.RelayFormatOpenAI:
		return info.RelayMode == relayconstant.RelayModeChatCompletions ||
			info.RelayMode == relayconstant.RelayModeResponses
	default:
		return false
	}
}

func (info *RelayInfo) ObserveUpstreamCreditsJSON(payload []byte) {
	if info.UpstreamCreditPriceUSD() != nil {
		info.ObserveUpstreamCredits(string(payload), false)
	}
}

func (info *RelayInfo) UpstreamCreditPriceUSD() *float64 {
	if !info.HasChannelMeta() || !info.SupportsUpstreamCreditBilling() {
		return nil
	}
	price := info.ChannelOtherSettings.UpstreamCreditPriceUSD
	if price == nil || info.ChannelOtherSettings.ValidateUpstreamCreditPrice() != nil {
		return nil
	}
	return price
}

// ObserveUpstreamCredits reads a per-request total from a trusted upstream
// response before protocol conversion. SSE usage can repeat its final total.
func (info *RelayInfo) ObserveUpstreamCredits(payload string, stream bool) {
	if info.UpstreamCreditPriceUSD() == nil {
		return
	}
	if stream {
		switch gjson.Get(payload, "type").String() {
		case "", "usage", "credit", "message_delta", "message_stop", "response.completed", "response.done", "response.incomplete":
		default:
			if gjson.Get(payload, "object").String() != "chat.completion.chunk" && !gjson.Get(payload, "choices").IsArray() {
				return
			}
		}
	}
	// Preserve explicit zero and keep the previous total if a later frame omits it.
	for _, path := range []string{
		"provider_usage.credits", "provider_usage.credit",
		"response.provider_usage.credits", "response.provider_usage.credit",
		"usage.credit", "usage.credits", "response.usage.credit", "response.usage.credits",
		"credit", "credits", "response.credit", "response.credits",
	} {
		value := gjson.Get(payload, path)
		if value.Type == gjson.String && gjson.Valid(value.Str) {
			value = gjson.Parse(value.Str)
		}
		if value.Type == gjson.Number && value.Num >= 0 && !math.IsNaN(value.Num) && !math.IsInf(value.Num, 0) {
			if !gjson.Valid(payload) {
				return
			}
			credits := value.Num
			info.UpstreamCredits = &credits
			return
		}
	}
}
