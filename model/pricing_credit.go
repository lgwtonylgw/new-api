package model

import (
	"maps"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// PricingCreditRange summarizes the configured sale prices of enabled
// channels for one model and group. Zero bounds mean only model pricing.
type PricingCreditRange struct {
	MinUSD          float64 `json:"min_usd,omitempty"`
	MaxUSD          float64 `json:"max_usd,omitempty"`
	HasModelPricing bool    `json:"has_model_pricing,omitempty"`
}

// GetGroupCreditPrices uses all enabled routing abilities, including models
// hidden from the model square.
func GetGroupCreditPrices() map[string]PricingCreditRange {
	return maps.Clone(getPricingSnapshot().creditPrices)
}

func (r PricingCreditRange) merge(other PricingCreditRange) PricingCreditRange {
	if other.MinUSD > 0 && (r.MinUSD == 0 || other.MinUSD < r.MinUSD) {
		r.MinUSD = other.MinUSD
	}
	r.MaxUSD = max(r.MaxUSD, other.MaxUSD)
	r.HasModelPricing = r.HasModelPricing || other.HasModelPricing
	return r
}

func (r PricingCreditRange) withChannelPrice(price float64, endpoints []constant.EndpointType) PricingCreditRange {
	if price == 0 || len(endpoints) == 0 {
		r.HasModelPricing = true
		return r
	}
	hasCreditEndpoint := false
	for _, endpoint := range endpoints {
		if isCreditPricingEndpoint(endpoint) {
			hasCreditEndpoint = true
		} else {
			r.HasModelPricing = true
		}
	}
	if !hasCreditEndpoint {
		return r
	}
	return r.merge(PricingCreditRange{MinUSD: price, MaxUSD: price})
}

type channelCreditPricing struct {
	price        float64
	modelMapping map[string]string
}

func getChannelCreditPrices() map[int]channelCreditPricing {
	// Read each channel's settings and model mapping once. Joining these JSON
	// fields onto every ability repeats them for every model and group.
	var channels []Channel
	if err := DB.Select("id", "settings", "model_mapping").
		Where("status = ?", common.ChannelStatusEnabled).Find(&channels).Error; err != nil {
		common.SysError("load channel credit prices: " + err.Error())
		return nil
	}
	prices := make(map[int]channelCreditPricing)
	for _, channel := range channels {
		if channel.OtherSettings == "" {
			continue
		}
		var settings dto.ChannelOtherSettings
		if err := common.UnmarshalJsonStr(channel.OtherSettings, &settings); err != nil {
			continue
		}
		if settings.UpstreamCreditPriceUSD == nil || settings.ValidateUpstreamCreditPrice() != nil {
			continue
		}
		pricing := channelCreditPricing{price: *settings.UpstreamCreditPriceUSD}
		if mapping := channel.GetModelMapping(); mapping != "" {
			if err := common.UnmarshalJsonStr(mapping, &pricing.modelMapping); err != nil {
				continue
			}
		}
		prices[channel.Id] = pricing
	}
	return prices
}

// Compatible channels infer Chat Completions by default, including for these
// embedding-only model families when no catalog endpoint was declared.
func isKnownEmbeddingModel(modelName string) bool {
	name := strings.ToLower(strings.TrimSpace(modelName))
	if namespace := strings.LastIndexByte(name, '/'); namespace >= 0 {
		name = name[namespace+1:]
	}
	return strings.HasPrefix(name, "text-embedding-") ||
		strings.HasPrefix(name, "gemini-embedding-") ||
		strings.HasPrefix(name, "qwen3-embedding-") ||
		strings.HasPrefix(name, "qwen3-vl-embedding") ||
		name == "embedding-v1"
}

// These are the catalog endpoints whose text relay can use upstream credits.
func isCreditPricingEndpoint(endpoint constant.EndpointType) bool {
	switch endpoint {
	case constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse, constant.EndpointTypeAnthropic:
		return true
	default:
		return false
	}
}
