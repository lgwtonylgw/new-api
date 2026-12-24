package openai

import (
	"fmt"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := responsesResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	info.ObserveResponseModel(responsesResponse.Model)
	responseBody = rewriteSGLangResponsesCreatedAt(info, responseBody, "created_at", responsesResponse.CreatedAt)

	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, responseBody)

	// compute usage
	usage := &dto.Usage{}
	service.ApplyResponsesUsage(usage, responsesResponse.Usage)
	// Count actual tool invocations from Output (not tool declarations).
	for _, output := range responsesResponse.Output {
		switch output.Type {
		case dto.BuildInCallWebSearchCall:
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		case dto.BuildInCallFileSearchCall:
			info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
		case dto.BuildInCallFunctionCall:
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
		}
	}
	info.ApplyVendorToolUsage(responseBody)
	info.ObserveUpstreamCreditsJSON(responseBody)
	info.ObserveUpstreamCostJSON(responseBody)

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	for i := range responsesResponse.Output {
		imageCounter.Observe(&responsesResponse.Output[i], &i)
	}
	imageCounter.Commit(info)

	return usage, nil
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	accumulator := service.NewResponsesUsageAccumulator(info)
	var firstFailure *types.NewAPIError
	var sentEvent, hasOutput bool

	helper.StreamScannerHandlerForBilling(c, resp, info, func(data string, sr *helper.StreamResult) {

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
			sr.Error(err)
			return
		}
		if streamResponse.Response != nil {
			data = string(rewriteSGLangResponsesCreatedAt(info, []byte(data), "response.created_at", streamResponse.Response.CreatedAt))
		}
		if streamResponse.Type == "" && gjson.Get(data, "error").IsObject() {
			streamResponse.Type = "error"
		}
		accumulator.Observe(&streamResponse, common.StringToByteSlice(data))
		if streamResponse.Delta != "" || streamResponse.Type == dto.ResponsesOutputTypeItemDone ||
			streamResponse.Item != nil && (streamResponse.Item.Name != "" || len(streamResponse.Item.Arguments) > 0) ||
			streamResponse.Response != nil && len(streamResponse.Response.Output) > 0 {
			hasOutput = true
		}
		if !sentEvent && !hasOutput && info.StreamStatus.ResponseFailed() && info.ChannelSetting.NoChargeEmptyFailure {
			firstFailure = types.NewErrorWithStatusCode(fmt.Errorf("upstream responses stream failed before output"), types.ErrorCodeEmptyResponse, http.StatusBadGateway)
			// Observe already captured the provider's error code for health reporting.
			sr.Stop(nil)
			return
		}
		// Keep observing billing events after disconnect, but only a terminal
		// frame actually flushed to the client may override cancellation.
		if c.Request.Context().Err() != nil {
			return
		}
		sentEvent = true
		if err := helper.ResponseChunkData(c, streamResponse, data); err != nil {
			if c.Request.Context().Err() == nil {
				sr.Stop(err)
			}
			return
		}
		if (streamResponse.Type == "response.completed" || streamResponse.Type == "response.done") &&
			streamResponse.Response != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) {
			sr.Done()
		}
	})

	if firstFailure != nil {
		return nil, firstFailure
	}
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	info.StreamStatus.RequireTerminal()
	if c.Request.Context().Err() == nil && info.StreamStatus.OutcomeSnapshot().MissingTerminal() && !info.StreamStatus.EndedWithoutEvent() {
		info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponseBody), "server_error", http.StatusBadGateway)
		_ = helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "error"}, `{"type":"error","code":"server_error","message":"upstream stream interrupted"}`)
	}
	if sentEvent && !hasOutput && info.StreamStatus.ResponseFailed() && info.ChannelSetting.NoChargeEmptyFailure && c.Request.Context().Err() == nil {
		return nil, types.NewErrorWithStatusCode(fmt.Errorf("upstream responses stream failed before output"), types.ErrorCodeEmptyResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	return accumulator.Finish(), nil
}

func rewriteSGLangResponsesCreatedAt(info *relaycommon.RelayInfo, payload []byte, path string, createdAt dto.IntValue) []byte {
	if info.GetChannelType() != constant.ChannelTypeSGLang {
		return payload
	}
	if !gjson.GetBytes(payload, path).Exists() {
		return payload
	}
	patched, err := sjson.SetBytes(payload, path, int(createdAt))
	if err != nil {
		return payload
	}
	return patched
}
