package relay

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

type RequestBilling struct {
	tokenMeta       *types.TokenCountMeta
	channelPrepared bool
	usedCredits     bool
}

// PrepareRequestBilling estimates request usage once. Text endpoints defer
// reserving quota until the channel and its billing method are known.
func PrepareRequestBilling(c *gin.Context, info *relaycommon.RelayInfo) (*RequestBilling, *types.NewAPIError) {
	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	meta := &types.TokenCountMeta{TokenType: types.TokenTypeTokenizer}
	if info.Request != nil && (needSensitiveCheck || constant.CountToken) {
		meta = info.Request.GetTokenCountMeta()
	} else {
		// Avoid building CombineText when only the pricing quantities are needed.
		switch request := info.Request.(type) {
		case *dto.GeneralOpenAIRequest:
			meta.MaxTokens = int(max(lo.FromPtr(request.MaxTokens), lo.FromPtr(request.MaxCompletionTokens)))
		case *dto.OpenAIResponsesRequest:
			meta.MaxTokens = int(lo.FromPtr(request.MaxOutputTokens))
		case *dto.ClaudeRequest:
			meta.MaxTokens = int(lo.FromPtr(request.MaxTokens))
		case *dto.ImageRequest:
			meta = request.GetTokenCountMeta()
		}
	}

	if needSensitiveCheck && meta != nil {
		if contains, words := service.CheckSensitiveText(meta.CombineText); contains {
			service.RequestPolicy(c).AddEvent(service.PolicyEvent{ErrorCode: string(types.ErrorCodeSensitiveWordsDetected), ErrorSource: "local", Decision: service.PolicyDecision{Action: "stop", Reason: "local_rejection", Source: "global"}, Health: "unchanged"})
			message := fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", "))
			logger.LogWarn(c, message)
			return nil, types.NewError(errors.New(message), types.ErrorCodeSensitiveWordsDetected)
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, info)
	if err != nil {
		if service.IsMediaInputError(err) {
			return nil, types.NewError(err, types.ErrorCodeCountTokenFailed, types.ErrOptionWithStatusCode(http.StatusBadRequest), types.ErrOptionWithSkipRetry())
		}
		return nil, types.NewError(err, types.ErrorCodeCountTokenFailed)
	}
	info.SetEstimatePromptTokens(tokens)

	billing := &RequestBilling{tokenMeta: meta}
	if info.SupportsUpstreamCreditBilling() {
		return billing, nil
	}
	return billing, billing.prepareModelPrice(c, info)
}

// PrepareForChannel reserves the selected attempt's quota in the same billing
// session. A larger reservation from an earlier attempt is reconciled at settlement.
func (b *RequestBilling) PrepareForChannel(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if !info.SupportsUpstreamCreditBilling() {
		return service.PrepareTieredBillingForSelectedGroup(c, info)
	}
	settings, _ := common.GetContextKeyType[dto.ChannelOtherSettings](c, constant.ContextKeyChannelOtherSetting)
	creditPrice := settings.UpstreamCreditPriceUSD
	if creditPrice != nil && settings.ValidateUpstreamCreditPrice() != nil {
		creditPrice = nil
	}
	if b.channelPrepared && !b.usedCredits && creditPrice == nil {
		return service.PrepareTieredBillingForSelectedGroup(c, info)
	}
	b.channelPrepared = true
	b.usedCredits = creditPrice != nil
	if creditPrice == nil {
		return b.prepareModelPrice(c, info)
	}
	// Keep the model price available as a fallback when upstream omits credits.
	if apiErr := b.loadModelPrice(c, info); apiErr != nil {
		return apiErr
	}
	creditsToReserve := settings.ReservedUpstreamCredits()
	quota, err := common.QuotaRoundStrict(creditsToReserve * *creditPrice * common.QuotaPerUnit)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest)
	}
	// Reserve the configured credits. Model pricing applies at settlement if credits are absent.
	previousForce := info.ForcePreConsume
	info.ForcePreConsume = true
	defer func() { info.ForcePreConsume = previousForce }()
	return service.PreConsumeBilling(c, max(1, quota), info)
}

func (b *RequestBilling) loadModelPrice(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	_, err := helper.ModelPriceHelper(c, info, info.GetEstimatePromptTokens(), b.tokenMeta)
	if err != nil {
		return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
	}
	return nil
}

func (b *RequestBilling) prepareModelPrice(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if apiErr := b.loadModelPrice(c, info); apiErr != nil {
		return apiErr
	}
	if info.PriceData.FreeModel {
		logger.LogInfo(c, common.LogText("model %s is free, skipping pre-consume", info.OriginModelName))
		return nil
	}
	return service.PreConsumeBilling(c, info.PriceData.QuotaToPreConsume, info)
}

// RefundFailedRequestBilling applies the common final-failure policy after all
// eligible attempts have ended. A settled BillingSession never refunds again.
func RefundFailedRequestBilling(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) *types.NewAPIError {
	if apiErr == nil {
		return nil
	}
	apiErr = service.NormalizeViolationFeeError(apiErr)
	if info.Billing != nil {
		info.Billing.Refund(c)
	}
	service.ChargeViolationFeeIfNeeded(c, info, apiErr)
	return apiErr
}

// WaiveEmptyStreamFailure turns a stream the upstream ended without a single
// event into a failed attempt when the channel does not charge such failures,
// so the reserved quota is refunded and the attempt is logged as an error.
// The error carries what the upstream sent instead, if anything. With the
// switch off the stream settles on the estimate as before. When the handler
// already ended the client's stream with its own final chunk, another
// channel's answer would arrive after that end, so the attempt is not
// retried.
func WaiveEmptyStreamFailure(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if !info.ChannelSetting.NoChargeEmptyFailure || !info.StreamStatus.EndedWithoutEvent() {
		return nil
	}
	message := i18n.T(c, i18n.MsgRelayUpstreamNoOutput)
	if text := info.StreamStatus.NonEventText(); text != "" {
		detail := text
		var errResponse dto.GeneralErrorResponse
		if common.UnmarshalJsonStr(text, &errResponse) == nil {
			if msg := errResponse.ToMessage(); msg != "" {
				detail = msg
			}
		}
		message += ": " + detail
	}
	var options []types.NewAPIErrorOptions
	if info.StreamStatus.WroteAfterNoEvent(c.Writer.Size()) {
		options = append(options, types.ErrOptionWithSkipRetry())
	}
	return types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeEmptyResponse, http.StatusBadGateway, options...)
}
