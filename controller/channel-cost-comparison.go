package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
)

const (
	channelCostComparisonTask = "channel_cost_comparison"
	costSourceUsage           = "usage"
	costSourceCredits         = "credits"
	costSourceGroupRatio      = "group_ratio"
	costComparisonOutputLimit = 512
)

var errChannelCostRequestPrepared = errors.New("Cost comparison request prepared")

type channelCostSide struct {
	ChannelID  int               `json:"channel_id" binding:"required,gt=0"`
	Source     string            `json:"source" binding:"required,oneof=usage credits group_ratio"`
	USDPerUnit float64           `json:"usd_per_unit" binding:"omitempty,gt=0,lte=1000"`
	GroupRates *channelCostRates `json:"group_rates,omitempty"`
}

type channelCostRates struct {
	Ratio      *float64 `json:"ratio" binding:"required,gte=0,lte=1000"`
	Input      *float64 `json:"input" binding:"required,gte=0,lte=1000000"`
	Output     *float64 `json:"output" binding:"required,gte=0,lte=1000000"`
	CacheRead  *float64 `json:"cache_read,omitempty" binding:"omitempty,gte=0,lte=1000000"`
	CacheWrite *float64 `json:"cache_write,omitempty" binding:"omitempty,gte=0,lte=1000000"`
}

type channelCostConfig struct {
	Channels      [2]channelCostSide    `json:"channels" binding:"dive"`
	Model         string                `json:"model" binding:"required,max=256"`
	Endpoint      constant.EndpointType `json:"endpoint" binding:"required,oneof=openai openai-response anthropic"`
	Stream        bool                  `json:"stream"`
	Reasoning     string                `json:"reasoning" binding:"omitempty,oneof=low medium high"`
	Rounds        int                   `json:"rounds" binding:"required,min=1,max=5"`
	StopAtUSD     float64               `json:"stop_at_usd" binding:"required,gt=0,lte=100"`
	DedicatedKeys bool                  `json:"dedicated_keys" binding:"required"`
}

type channelCostTaskPayload struct {
	channelCostConfig
	UserID int `json:"user_id"`
}

type channelCostRequestProfile struct {
	Endpoint    string `json:"endpoint"`
	MaxOutput   uint   `json:"max_output"`
	Reasoning   string `json:"reasoning,omitempty"`
	ServiceTier string `json:"service_tier,omitempty"`
}

type channelCostSample struct {
	RequestProfile     *channelCostRequestProfile `json:"request_profile,omitempty"`
	Turn               int                        `json:"turn"`
	ChannelID          int                        `json:"channel_id"`
	Scenario           string                     `json:"scenario"`
	Round              int                        `json:"round"`
	Status             int                        `json:"status,omitempty"`
	Error              string                     `json:"error,omitempty"`
	Verified           bool                       `json:"verified"`
	ReturnedModel      string                     `json:"returned_model,omitempty"`
	MappedModel        string                     `json:"mapped_model,omitempty"`
	RequestFingerprint string                     `json:"request_fingerprint,omitempty"`
	DurationMS         int64                      `json:"duration_ms"`
	FirstResponseMS    *int64                     `json:"first_response_ms,omitempty"`
	InputTokens        int                        `json:"input_tokens"`
	OutputTokens       int                        `json:"output_tokens"`
	CacheReadTokens    int                        `json:"cache_read_tokens"`
	CacheWriteTokens   int                        `json:"cache_write_tokens"`
	UsageSource        string                     `json:"usage_source,omitempty"`
	RawUnits           *float64                   `json:"raw_units,omitempty"`
	CostUSD            *float64                   `json:"cost_usd,omitempty"`
}

type channelCostReport struct {
	Channels   [2]string           `json:"channels"`
	Samples    []channelCostSample `json:"samples"`
	Planned    int                 `json:"planned"`
	StopReason string              `json:"stop_reason,omitempty"`
}

func StartChannelCostComparison(c *gin.Context) {
	var config channelCostConfig
	if err := c.ShouldBindJSON(&config); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid cost comparison settings"})
		return
	}
	config.Model = strings.TrimSpace(config.Model)
	if _, err := loadChannelCostPair(config); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	task, created, err := service.EnqueueSystemTask(channelCostComparisonTask, channelCostTaskPayload{
		channelCostConfig: config,
		UserID:            c.GetInt("id"),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !created {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "A cost comparison is already running"})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": task.ToResponse()})
}

func GetChannelCostComparison(c *gin.Context) {
	var task *model.SystemTask
	var err error
	if id := c.Query("task_id"); id != "" {
		task, err = model.GetSystemTaskByTaskID(id)
		if err == nil && (task == nil || task.Type != channelCostComparisonTask) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Cost comparison not found"})
			return
		}
	} else {
		task, err = model.GetLatestSystemTask(channelCostComparisonTask)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if task == nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": nil})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": task.ToResponse()})
}

func loadChannelCostPair(config channelCostConfig) ([2]*model.Channel, error) {
	var channels [2]*model.Channel
	if config.Channels[0].ChannelID == config.Channels[1].ChannelID {
		return channels, errors.New("Select two different channels")
	}
	if config.Endpoint == constant.EndpointTypeAnthropic && config.Reasoning != "" {
		return channels, errors.New("Use channel defaults for Messages reasoning")
	}
	for i, side := range config.Channels {
		if side.Source == costSourceGroupRatio {
			if side.GroupRates == nil || side.GroupRates.Ratio == nil || side.GroupRates.Input == nil || side.GroupRates.Output == nil {
				return channels, errors.New("Set the upstream group ratio and base input and output prices")
			}
		} else if side.USDPerUnit <= 0 {
			return channels, errors.New("Set the upstream cost per unit")
		}
		channel, err := model.GetChannelById(side.ChannelID, true)
		if err != nil || channel == nil {
			return channels, errors.New("Selected channel is unavailable")
		}
		if channel.ChannelInfo.IsMultiKey || len(channel.GetKeys()) != 1 || strings.TrimSpace(channel.Key) == "" {
			return channels, errors.New("Each channel must have a single dedicated test key")
		}
		authInfo := &relaycommon.RelayInfo{
			IsChannelTest: true,
			ChannelMeta:   &relaycommon.ChannelMeta{ApiKey: channel.Key, HeadersOverride: channel.GetHeaderOverride()},
		}
		headers, err := relaychannel.ResolveHeaderOverride(authInfo, nil)
		if err != nil || !channelCostHeadersKeepIdentity(channel.Key, channel.GetBaseURL(), headers) {
			return channels, errors.New("Benchmark header overrides change the upstream billing identity")
		}
		if config.Model == "" || !slices.ContainsFunc(channel.GetModels(), func(name string) bool {
			return strings.TrimSpace(name) == config.Model
		}) {
			return channels, errors.New("Select a model configured on both channels")
		}
		channels[i] = channel
	}
	if strings.TrimSpace(channels[0].Key) == strings.TrimSpace(channels[1].Key) {
		return channels, errors.New("The comparison requires two distinct test keys")
	}
	return channels, nil
}

type channelCostComparisonHandler struct{}

func (channelCostComparisonHandler) Type() string { return channelCostComparisonTask }

func (channelCostComparisonHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	var payload channelCostTaskPayload
	if err := task.DecodePayload(&payload); err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, errors.New("Invalid cost comparison settings"))
		return
	}
	channels, err := loadChannelCostPair(payload.channelCostConfig)
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	report := runChannelCostComparison(ctx, channels, payload, task.TaskID, service.NewSystemTaskProgressReporter(task, runnerID))
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, report, nil)
}

type channelCostCase struct {
	name        string
	expected    string
	messages    []dto.Message
	cacheMarker string
}

func channelCostCases(runID string, round, side int) []channelCostCase {
	var fixture strings.Builder
	marker := fmt.Sprintf("Reference %s/%d/%c.", runID, round, 'A'+side)
	fixture.WriteString(marker + "\n")
	for i := 1; i <= 85; i++ {
		fmt.Fprintf(&fixture, "Record %03d: the warehouse received a shipment of fabric, paper, and metal fittings. Staff checked the delivery record, counted the containers, and set aside one sample from each shipment for an inspection.\n", i)
	}
	fixture.WriteString("Reply with the single word READY.")
	first := dto.Message{Role: "user", Content: fixture.String()}
	return []channelCostCase{
		{name: "short", expected: "OK", messages: []dto.Message{{Role: "user", Content: "Reply with the single word OK."}}},
		{name: "cold", expected: "READY", messages: []dto.Message{first}, cacheMarker: marker},
		{name: "warm", expected: "NORTH", cacheMarker: marker, messages: []dto.Message{
			first, {Role: "assistant", Content: "READY"},
			{Role: "user", Content: "Reply with the single word NORTH."},
		}},
		{name: "warm", expected: "EAST", cacheMarker: marker, messages: []dto.Message{
			first, {Role: "assistant", Content: "READY"},
			{Role: "user", Content: "Reply with the single word NORTH."}, {Role: "assistant", Content: "NORTH"},
			{Role: "user", Content: "Reply with the single word EAST."},
		}},
	}
}

// Validate and fingerprint the converted request just before sending it,
// including requests converted by the shared Chat to Responses policy.
type channelCostProbeAdaptor struct {
	relaychannel.Adaptor
	probe *channelTestProbe
}

func (a *channelCostProbeAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (any, error) {
	probe := a.probe
	headers, err := relaychannel.ResolveHeaderOverride(info, c)
	if err != nil || !channelCostHeadersKeepIdentity(info.ApiKey, info.ChannelBaseUrl, headers) {
		probe.rejected = "credentials_changed"
		return nil, errors.New("Benchmark header overrides change the upstream billing identity")
	}
	data, err := io.ReadAll(body)
	if err != nil {
		probe.rejected = "request_unbounded"
		return nil, err
	}
	if err := probe.recordEffectiveRequest(info.RequestURLPath, data); err != nil {
		return nil, err
	}
	if probe.prepareOnly {
		return nil, errChannelCostRequestPrepared
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(data))
	return a.Adaptor.DoRequest(c, info, bytes.NewReader(data))
}

func channelCostHeadersKeepIdentity(key, baseURL string, headers map[string]string) bool {
	for name, value := range headers {
		switch name {
		case "authorization":
			parts := strings.Fields(value)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] != strings.TrimSpace(key) {
				return false
			}
		case "api-key", "x-api-key", "x-goog-api-key":
			if strings.TrimSpace(value) != strings.TrimSpace(key) {
				return false
			}
		case "host":
			base, err := url.Parse(baseURL)
			if err != nil || !strings.EqualFold(value, base.Host) {
				return false
			}
		}
	}
	return true
}

func (probe *channelTestProbe) beforeUpstreamRequest(req *http.Request) error {
	if probe.billingBase != nil {
		headers := make(map[string]string)
		for _, name := range []string{"authorization", "api-key", "x-api-key", "x-goog-api-key"} {
			if values := req.Header.Values(name); len(values) != 0 {
				headers[name] = strings.Join(values, ",")
			}
		}
		hasCredentials := len(headers) > 0
		if req.Host != "" {
			headers["host"] = req.Host
		}
		if !hasCredentials ||
			!strings.EqualFold(req.URL.Host, probe.billingBase.Host) || req.URL.Scheme != probe.billingBase.Scheme ||
			!channelCostHeadersKeepIdentity(probe.billingKey, probe.billingBase.String(), headers) {
			probe.rejected = "credentials_changed"
			return errors.New("The generation request uses a different upstream billing identity")
		}
	}
	if req.GetBody == nil {
		return nil
	}
	reader, err := req.GetBody()
	if err != nil {
		probe.rejected = "request_unbounded"
		return err
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		probe.rejected = "request_unbounded"
		return err
	}
	return probe.recordEffectiveRequest(probe.info.RequestURLPath, data)
}

func (probe *channelTestProbe) recordEffectiveRequest(path string, data []byte) error {
	modelName := gjson.GetBytes(data, "model").String()
	if modelName == "" {
		modelName = probe.info.GetUpstreamModelName()
	}
	if channelCostRequestUsesTools(data, modelName) {
		probe.rejected = "request_uses_tools"
		return errors.New("Cost comparison does not support tool or search requests")
	}
	limit, ok := costComparisonOutputCap(data, probe.maxOutput)
	if !ok {
		probe.rejected = "request_unbounded"
		return errors.New("Cost comparison requires a bounded text request")
	}
	fingerprint, err := channelCostRequestFingerprint(path, data, probe.cacheMarker)
	if err != nil {
		probe.rejected = "request_unbounded"
		return err
	}
	probe.fingerprint = fingerprint
	reasoning := gjson.GetBytes(data, "reasoning.effort").String()
	if reasoning == "" {
		reasoning = gjson.GetBytes(data, "reasoning_effort").String()
	}
	probe.requestProfile = &channelCostRequestProfile{
		Endpoint: path, MaxOutput: limit, Reasoning: reasoning,
		ServiceTier: gjson.GetBytes(data, "service_tier").String(),
	}
	return nil
}

func channelCostRequestUsesTools(body []byte, modelName string) bool {
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(modelName)), "search-preview") {
		return true
	}
	for _, path := range []string{"tools", "functions", "web_search_options", "search_options", "search_parameters"} {
		field := gjson.GetBytes(body, path)
		if field.Exists() && field.Type != gjson.Null &&
			(!field.IsArray() || len(field.Array()) > 0) {
			return true
		}
	}
	for _, path := range []string{"enable_search", "parameters.enable_search"} {
		field := gjson.GetBytes(body, path)
		if field.Exists() && field.Type != gjson.Null && field.Type != gjson.False {
			return true
		}
	}
	return false
}

func channelCostRequestFingerprint(path string, body []byte, marker string) (string, error) {
	if marker != "" {
		body = bytes.ReplaceAll(body, []byte(marker), []byte("Reference benchmark."))
	}
	var fields map[string]any
	if err := common.Unmarshal(body, &fields); err != nil {
		return "", err
	}
	delete(fields, "model") // The report compares the model separately.
	canonical, err := common.Marshal(fields)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte(path+"\n"), canonical...))), nil
}

func (cfg channelCostConfig) request(test channelCostCase) dto.Request {
	limit := uint(costComparisonOutputLimit)
	switch cfg.Endpoint {
	case constant.EndpointTypeOpenAIResponse:
		input := make([]map[string]string, 0, len(test.messages))
		for _, msg := range test.messages {
			input = append(input, map[string]string{"role": msg.Role, "content": msg.StringContent()})
		}
		raw, _ := common.Marshal(input)
		req := &dto.OpenAIResponsesRequest{Model: cfg.Model, Input: raw, Stream: &cfg.Stream, MaxOutputTokens: &limit}
		if cfg.Reasoning != "" {
			req.Reasoning = &dto.Reasoning{Effort: cfg.Reasoning}
		}
		return req
	case constant.EndpointTypeAnthropic:
		messages := make([]dto.ClaudeMessage, 0, len(test.messages))
		for i, msg := range test.messages {
			content := msg.Content
			if i == 0 && test.name != "short" {
				message := msg.StringContent()
				content = []dto.ClaudeMediaMessage{{Type: "text", Text: &message, CacheControl: []byte(`{"type":"ephemeral"}`)}}
			}
			messages = append(messages, dto.ClaudeMessage{Role: msg.Role, Content: content})
		}
		return &dto.ClaudeRequest{Model: cfg.Model, Stream: &cfg.Stream, MaxTokens: &limit, Messages: messages}
	default:
		req := &dto.GeneralOpenAIRequest{
			Model: cfg.Model, Stream: &cfg.Stream, Messages: slices.Clone(test.messages),
			MaxTokens: &limit, ReasoningEffort: cfg.Reasoning,
		}
		if cfg.Stream {
			req.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
		}
		return req
	}
}

// Validate the actual converted payload so parameter overrides cannot widen the
// output limit or request multiple generations.
func costComparisonOutputCap(body []byte, maxOutput uint) (uint, bool) {
	var limit uint
	for _, path := range []string{"max_output_tokens", "max_completion_tokens", "max_tokens"} {
		field := gjson.GetBytes(body, path)
		if !field.Exists() {
			continue
		}
		value := field.Float()
		if field.Type != gjson.Number || value < 1 || value > float64(maxOutput) || value != math.Trunc(value) {
			return 0, false
		}
		if limit == 0 {
			limit = uint(value)
		}
	}
	n := gjson.GetBytes(body, "n")
	return limit, limit > 0 && (!n.Exists() || n.Type == gjson.Number && n.Float() == 1)
}

type channelCostCounter struct {
	Requests   *int64           `json:"requests"`
	ActualCost *decimal.Decimal `json:"actual_cost"`
}

func readChannelCostCounter(ctx context.Context, channel *model.Channel) (channelCostCounter, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var counter channelCostCounter
	url := strings.TrimRight(channel.GetBaseURL(), "/") + "/v1/usage"
	body, err := getChannelResponseBody(ctx, http.MethodGet, url, channel, GetAuthHeader(strings.TrimSpace(channel.Key)))
	if err != nil {
		return counter, err
	}
	var data struct {
		IsValid *bool `json:"isValid"`
		Usage   struct {
			Total channelCostCounter `json:"total"`
		} `json:"usage"`
	}
	if err := common.Unmarshal(body, &data); err != nil {
		return counter, err
	}
	counter = data.Usage.Total
	if (data.IsValid != nil && !*data.IsValid) || counter.Requests == nil || *counter.Requests < 0 ||
		counter.ActualCost == nil || counter.ActualCost.IsNegative() || counter.ActualCost.GreaterThan(decimal.NewFromInt(1_000_000_000)) {
		return counter, errors.New("Upstream key usage does not include cumulative actual cost")
	}
	return counter, nil
}

func channelCostDelta(before, after channelCostCounter) (decimal.Decimal, bool, bool) {
	count := *after.Requests - *before.Requests
	cost := after.ActualCost.Sub(*before.ActualCost)
	return cost, count == 1 && !cost.IsNegative(), count < 0 || count > 1 || cost.IsNegative() || count == 0 && !cost.IsZero()
}

func waitChannelCostDelta(ctx context.Context, channel *model.Channel, before channelCostCounter) (decimal.Decimal, string) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for {
		after, err := readChannelCostCounter(ctx, channel)
		if err == nil {
			cost, matched, contaminated := channelCostDelta(before, after)
			if matched {
				return cost, ""
			}
			if contaminated {
				return decimal.Zero, "usage_changed"
			}
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return decimal.Zero, "usage_pending"
		case <-timer.C:
		}
	}
}

func runChannelCostComparison(ctx context.Context, channels [2]*model.Channel, payload channelCostTaskPayload, runID string, progress func(int, int)) channelCostReport {
	report := channelCostReport{
		Channels: [2]string{channels[0].Name, channels[1].Name},
		Planned:  8 * payload.Rounds,
		Samples:  make([]channelCostSample, 0, 8*payload.Rounds),
	}
	progress(0, report.Planned)
	// Validate both channels' converted requests before any generation request
	// can spend money. Runtime validation still guards the final wire request.
	for i, channel := range channels {
		for turn, test := range channelCostCases(runID, 1, i) {
			if ctx.Err() != nil {
				report.StopReason = "time_limit"
				return report
			}
			probe := payload.newProbe(test, i, channel)
			probe.prepareOnly = true
			runChannelTest(ctx, channel, payload.UserID, payload.Model, string(payload.Endpoint), payload.Stream, probe)
			if probe.fingerprint != "" {
				continue
			}
			report.StopReason = probe.rejected
			if report.StopReason == "" {
				report.StopReason = "request_unbounded"
			}
			report.Samples = append(report.Samples, channelCostSample{
				ChannelID: channel.Id, Round: 1, Turn: turn + 1, Scenario: test.name, Error: "request_failed",
			})
			return report
		}
	}
	// Check both sources before sending any billable requests.
	var baselines [2]channelCostCounter
	for i, side := range payload.Channels {
		if side.Source == costSourceUsage {
			counter, err := readChannelCostCounter(ctx, channels[i])
			if err != nil {
				report.StopReason = "usage_unavailable"
				return report
			}
			baselines[i] = counter
		}
	}
	var spent decimal.Decimal
	stopAt := decimal.NewFromFloat(payload.StopAtUSD)
	for round := 1; round <= payload.Rounds; round++ {
		cases := [2][]channelCostCase{channelCostCases(runID, round, 0), channelCostCases(runID, round, 1)}
		for turn := range cases[0] {
			for _, offset := range []int{0, 1} {
				if ctx.Err() != nil {
					report.StopReason = "time_limit"
					return report
				}
				if spent.GreaterThanOrEqual(stopAt) {
					report.StopReason = "cost_limit"
					return report
				}
				i := (round - 1 + offset) % 2
				sample, cost, stop := runChannelCostSample(ctx, channels[i], payload, cases[i][turn], round, i, baselines[i])
				sample.Turn = turn + 1
				report.Samples = append(report.Samples, sample)
				progress(len(report.Samples), report.Planned)
				if stop != "" {
					report.StopReason = stop
					return report
				}
				if payload.Channels[i].Source == costSourceUsage {
					*baselines[i].Requests += 1
					*baselines[i].ActualCost = baselines[i].ActualCost.Add(cost)
				}
				spent = spent.Add(decimal.NewFromFloat(*sample.CostUSD))
			}
		}
	}
	return report
}

func (payload channelCostTaskPayload) newProbe(test channelCostCase, sideIndex int, channel *model.Channel) *channelTestProbe {
	side := payload.Channels[sideIndex]
	probe := &channelTestProbe{request: payload.request(test), maxOutput: costComparisonOutputLimit, cacheMarker: test.cacheMarker}
	if side.Source == costSourceCredits {
		probe.creditPrice = &side.USDPerUnit
	} else if side.Source == costSourceUsage {
		probe.billingBase, _ = url.Parse(channel.GetBaseURL())
		probe.billingKey = channel.Key
	}
	return probe
}

func runChannelCostSample(ctx context.Context, channel *model.Channel, payload channelCostTaskPayload, test channelCostCase, round, sideIndex int, before channelCostCounter) (channelCostSample, decimal.Decimal, string) {
	side := payload.Channels[sideIndex]
	probe := payload.newProbe(test, sideIndex, channel)
	probeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	start := time.Now()
	result := runChannelTest(probeCtx, channel, payload.UserID, payload.Model, string(payload.Endpoint), payload.Stream, probe)
	probeTimedOut := probeCtx.Err() == context.DeadlineExceeded
	cancel()
	sample := channelCostSample{
		ChannelID: channel.Id, Round: round, Scenario: test.name, Status: probe.status, DurationMS: time.Since(start).Milliseconds(),
		RequestFingerprint: probe.fingerprint,
		RequestProfile:     probe.requestProfile,
	}
	if probe.rejected != "" {
		sample.Error = "request_failed"
		return sample, decimal.Zero, probe.rejected
	}
	if info := probe.info; info != nil {
		sample.MappedModel = info.GetUpstreamModelName()
		if info.ResponseModel != nil {
			sample.ReturnedModel = info.ResponseModel.ReturnedModel
		}
		if payload.Stream && info.FirstResponseTime.After(info.StartTime) {
			ms := info.FirstResponseTime.Sub(info.StartTime).Milliseconds()
			sample.FirstResponseMS = &ms
		}
	}
	if usage := probe.usage; usage != nil {
		sample.InputTokens = max(usage.PromptTokens, usage.InputTokens)
		sample.OutputTokens = max(usage.CompletionTokens, usage.OutputTokens)
		sample.CacheReadTokens = max(usage.PromptCacheHitTokens, usage.PromptTokensDetails.CachedTokens)
		sample.CacheWriteTokens = max(usage.PromptTokensDetails.CacheCreationTokensTotal(), usage.ClaudeCacheCreation5mTokens+usage.ClaudeCacheCreation1hTokens)
		if usage.InputTokensDetails != nil {
			sample.CacheReadTokens = max(sample.CacheReadTokens, usage.InputTokensDetails.CachedTokens)
			sample.CacheWriteTokens = max(sample.CacheWriteTokens, usage.InputTokensDetails.CacheCreationTokensTotal())
		}
		sample.UsageSource = usage.UsageSource
	}
	switch {
	case probeTimedOut:
		sample.Error = "timeout"
	case result.localErr != nil || result.newAPIError != nil:
		sample.Error = "request_failed"
	case !costComparisonStreamComplete(probe.info):
		sample.Error = "incomplete"
	default:
		sample.Verified = strings.EqualFold(strings.TrimSpace(costComparisonOutput(probe.response, payload.Stream)), test.expected)
	}
	var units decimal.Decimal
	switch side.Source {
	case costSourceGroupRatio:
		if sample.Error != "" || probe.usage == nil || sample.OutputTokens <= 0 {
			return sample, decimal.Zero, "estimate_unavailable"
		}
		claudeUsage := probe.usage.UsageSemantic == "anthropic" ||
			probe.usage.UsageSemantic == "" && probe.info != nil && probe.info.GetFinalRequestRelayFormat() == types.RelayFormatClaude
		hasCachedInput := claudeUsage && (sample.CacheReadTokens > 0 || sample.CacheWriteTokens > 0)
		if sample.InputTokens <= 0 && !hasCachedInput {
			return sample, decimal.Zero, "estimate_unavailable"
		}
		cost, ok := estimateChannelGroupCost(*side.GroupRates, *probe.usage, sample, claudeUsage)
		if !ok {
			return sample, decimal.Zero, "estimate_unavailable"
		}
		value := cost.InexactFloat64()
		sample.CostUSD = &value
		return sample, decimal.Zero, ""
	case costSourceUsage:
		var stop string
		units, stop = waitChannelCostDelta(ctx, channel, before)
		if stop != "" {
			return sample, decimal.Zero, stop
		}
	case costSourceCredits:
		if probe.info == nil || probe.info.UpstreamCredits == nil || *probe.info.UpstreamCredits > 1_000_000_000 {
			return sample, decimal.Zero, "credits_unavailable"
		}
		units = decimal.NewFromFloat(*probe.info.UpstreamCredits)
	}
	raw := units.InexactFloat64()
	cost := units.Mul(decimal.NewFromFloat(side.USDPerUnit)).InexactFloat64()
	sample.RawUnits, sample.CostUSD = &raw, &cost
	return sample, units, ""
}

func estimateChannelGroupCost(rates channelCostRates, usage dto.Usage, observed channelCostSample, claudeUsage bool) (decimal.Decimal, bool) {
	usage.PromptTokens = observed.InputTokens
	usage.CompletionTokens = observed.OutputTokens
	usage.PromptTokensDetails.CachedTokens = observed.CacheReadTokens
	usage.PromptTokensDetails.CacheWriteTokens = observed.CacheWriteTokens
	if claudeUsage {
		usage.UsageSemantic = "anthropic"
	}
	// Normalize totals before applying the benchmark's flat prices. The same
	// configured cache-write price applies to all cache lifetimes.
	tokens := service.BuildTieredTokenParams(&usage, claudeUsage, map[string]bool{
		"cr": true, "cc": true, "cc1h": true, "cc12h": true,
	})
	var total decimal.Decimal
	for _, item := range []struct {
		tokens float64
		price  float64
	}{
		{tokens.P, *rates.Input},
		{tokens.C, *rates.Output},
		{tokens.CR, lo.FromPtrOr(rates.CacheRead, *rates.Input)},
		{tokens.CC + tokens.CC1h + tokens.CC12h, lo.FromPtrOr(rates.CacheWrite, *rates.Input)},
	} {
		if item.tokens < 0 || item.tokens > math.MaxInt32 {
			return decimal.Zero, false
		}
		total = total.Add(decimal.NewFromFloat(item.tokens).Mul(decimal.NewFromFloat(item.price)))
	}
	return total.Mul(decimal.NewFromFloat(*rates.Ratio)).Shift(-6), true
}

func costComparisonStreamComplete(info *relaycommon.RelayInfo) bool {
	if info == nil || info.StreamStatus == nil {
		return true
	}
	outcome := info.StreamStatus.OutcomeSnapshot()
	return info.StreamStatus.IsNormalEnd() && !outcome.HasErrors &&
		(outcome.Response == relaycommon.ResponseOutcomeCompleted ||
			!outcome.ExpectsTerminal && outcome.Response == relaycommon.ResponseOutcomeUnknown)
}

func costComparisonOutput(response []byte, stream bool) string {
	if !stream {
		if text := gjson.GetBytes(response, "choices.0.message.content").String(); text != "" {
			return text
		}
		if status := gjson.GetBytes(response, "status").String(); status != "" && status != "completed" {
			return ""
		}
		var output strings.Builder
		for _, item := range gjson.GetBytes(response, "output").Array() {
			for _, content := range item.Get("content").Array() {
				if content.Get("type").String() == "output_text" {
					output.WriteString(content.Get("text").String())
				}
			}
		}
		for _, text := range gjson.GetBytes(response, "content.#(type==\"text\")#.text").Array() {
			output.WriteString(text.String())
		}
		return output.String()
	}
	var output strings.Builder
	for line := range bytes.SplitSeq(response, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		event := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		switch gjson.GetBytes(event, "type").String() {
		case "response.output_text.delta":
			output.WriteString(gjson.GetBytes(event, "delta").String())
		case "content_block_delta":
			if gjson.GetBytes(event, "delta.type").String() == "text_delta" {
				output.WriteString(gjson.GetBytes(event, "delta.text").String())
			}
		case "content_block_start":
			if gjson.GetBytes(event, "content_block.type").String() == "text" {
				output.WriteString(gjson.GetBytes(event, "content_block.text").String())
			}
		default:
			output.WriteString(gjson.GetBytes(event, "choices.0.delta.content").String())
		}
	}
	return output.String()
}
