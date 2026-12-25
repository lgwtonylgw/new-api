package controller

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

var completionRatioMetaOptionKeys = []string{
	"ModelPrice",
	"ModelRatio",
	"CompletionRatio",
	"CacheRatio",
	"CreateCacheRatio",
	"ImageRatio",
	"AudioRatio",
	"AudioCompletionRatio",
}

var adminVisibleCredentialOptionKeys = map[string]struct{}{
	"GitHubClientSecret":                             {},
	"discord.client_secret":                          {},
	"oidc.client_secret":                             {},
	"telegram.client_secret":                         {},
	"TelegramBotToken":                               {},
	"performance_setting.monitor_telegram_bot_token": {},
	"LinuxDOClientSecret":                            {},
	"WeChatCallbackToken":                            {},
	"WeChatEncodingAESKey":                           {},
	"WeChatServerToken":                              {},
	"SMTPToken":                                      {},
}

func isAdminVisibleCredentialOptionKey(key string) bool {
	_, ok := adminVisibleCredentialOptionKeys[key]
	return ok
}

func isPaymentComplianceOptionKey(key string) bool {
	return strings.HasPrefix(key, "payment_setting.compliance_")
}

func isPositiveOptionValue(value string) bool {
	intValue, err := strconv.Atoi(strings.TrimSpace(value))
	if err == nil {
		return intValue > 0
	}
	floatValue, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return err == nil && floatValue > 0
}

func collectModelNamesFromOptionValue(raw string, modelNames map[string]struct{}) {
	if strings.TrimSpace(raw) == "" {
		return
	}

	var parsed map[string]any
	if err := common.UnmarshalJsonStr(raw, &parsed); err != nil {
		return
	}

	for modelName := range parsed {
		modelNames[modelName] = struct{}{}
	}
}

func buildCompletionRatioMetaValue(optionValues map[string]string) string {
	modelNames := make(map[string]struct{})
	for _, key := range completionRatioMetaOptionKeys {
		collectModelNamesFromOptionValue(optionValues[key], modelNames)
	}

	meta := make(map[string]ratio_setting.CompletionRatioInfo, len(modelNames))
	for modelName := range modelNames {
		meta[modelName] = ratio_setting.GetCompletionRatioInfo(modelName)
	}

	jsonBytes, err := common.Marshal(meta)
	if err != nil {
		return "{}"
	}
	return string(jsonBytes)
}

func GetOptions(c *gin.Context) {
	var options []*model.Option
	optionValues := make(map[string]string)
	common.OptionMapRWMutex.Lock()
	for k, v := range common.OptionMap {
		if k == "theme.frontend" || k == "billing_setting.billing_mode" || k == "billing_setting.billing_expr" ||
			k == "payment_setting.alipay_manual_enabled" || k == "payment_setting.alipay_qr_code_url" || k == "payment_setting.alipay_payee_name" {
			continue
		}
		value := common.Interface2String(v)
		if k == "performance_setting.pool_alerts" {
			encoded, _ := common.Marshal(performance_setting.GetPerformanceSettingSnapshot().PoolAlerts)
			value = string(encoded)
		}
		if k == "PayMethods" {
			value = operation_setting.PayMethods2JsonString()
		}
		isSensitiveKey := strings.HasSuffix(k, "Token") ||
			strings.HasSuffix(k, "token") ||
			strings.HasSuffix(k, "Secret") ||
			strings.HasSuffix(k, "Key") ||
			strings.HasSuffix(k, "secret") ||
			strings.HasSuffix(k, "api_key") ||
			strings.HasSuffix(k, "private_key")
		if isSensitiveKey && !isAdminVisibleCredentialOptionKey(k) {
			continue
		}
		options = append(options, &model.Option{
			Key:   k,
			Value: value,
		})
		if slices.Contains(completionRatioMetaOptionKeys, k) {
			optionValues[k] = value
		}
	}
	common.OptionMapRWMutex.Unlock()
	// Display the same effective expressions used by pricing and settlement,
	// including built-in defaults absent from persisted administrator options.
	for key, values := range map[string]map[string]string{
		"billing_setting.billing_mode": billing_setting.GetBillingModeCopy(),
		"billing_setting.billing_expr": billing_setting.GetBillingExprCopy(),
	} {
		encoded, err := common.Marshal(values)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
			return
		}
		options = append(options, &model.Option{Key: key, Value: string(encoded)})
	}
	options = append(options, &model.Option{
		Key:   "CompletionRatioMeta",
		Value: buildCompletionRatioMetaValue(optionValues),
	})
	options = append(options, &model.Option{
		Key:   "payment_setting.epusdt_secret_configured",
		Value: strconv.FormatBool(strings.TrimSpace(operation_setting.GetPaymentSetting().EpusdtSecretKey) != ""),
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    options,
	})
}

type OptionUpdateRequest struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

type PerformanceOptionsUpdateRequest struct {
	DiskCacheEnabled        bool                                   `json:"disk_cache_enabled"`
	DiskCacheThresholdMB    int                                    `json:"disk_cache_threshold_mb"`
	DiskCacheMaxSizeMB      int                                    `json:"disk_cache_max_size_mb"`
	DiskCachePath           string                                 `json:"disk_cache_path"`
	MonitorEnabled          bool                                   `json:"monitor_enabled"`
	MonitorCPUThreshold     int                                    `json:"monitor_cpu_threshold"`
	MonitorMemoryThreshold  int                                    `json:"monitor_memory_threshold"`
	MonitorDiskThreshold    int                                    `json:"monitor_disk_threshold"`
	MonitorAlertEnabled     bool                                   `json:"monitor_alert_enabled"`
	ChannelAlertEnabled     *bool                                  `json:"channel_alert_enabled"`
	PoolAlerts              *performance_setting.PoolAlertSettings `json:"pool_alerts"`
	MonitorTelegramBotToken string                                 `json:"monitor_telegram_bot_token"`
	MonitorTelegramChatID   string                                 `json:"monitor_telegram_chat_id"`
}

func UpdatePerformanceOptions(c *gin.Context) {
	var request PerformanceOptionsUpdateRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if request.DiskCacheThresholdMB < 1 || request.DiskCacheMaxSizeMB < 100 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid disk cache settings"))
		return
	}
	if request.MonitorCPUThreshold < 0 || request.MonitorCPUThreshold > 100 ||
		request.MonitorMemoryThreshold < 0 || request.MonitorMemoryThreshold > 100 ||
		request.MonitorDiskThreshold < 0 || request.MonitorDiskThreshold > 100 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Monitor thresholds must be between 0 and 100"))
		return
	}
	request.MonitorTelegramBotToken = strings.TrimSpace(request.MonitorTelegramBotToken)
	request.MonitorTelegramChatID = strings.TrimSpace(request.MonitorTelegramChatID)
	current := performance_setting.GetPerformanceSettingSnapshot()
	channelAlerts := current.ChannelAlertEnabled
	if request.ChannelAlertEnabled != nil {
		channelAlerts = *request.ChannelAlertEnabled
	}
	alerts := current.PoolAlerts
	if request.PoolAlerts != nil {
		alerts = *request.PoolAlerts
		alerts.Configured = true
		if !alerts.Prepare() {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid model pool thresholds or upstream mapping"))
			return
		}
	}
	if err := service.ValidateSystemMetricAlertSettings(request.MonitorAlertEnabled || channelAlerts || alerts.Any(), request.MonitorTelegramBotToken, request.MonitorTelegramChatID); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}

	values := map[string]string{
		"performance_setting.disk_cache_enabled":         strconv.FormatBool(request.DiskCacheEnabled),
		"performance_setting.disk_cache_threshold_mb":    strconv.Itoa(request.DiskCacheThresholdMB),
		"performance_setting.disk_cache_max_size_mb":     strconv.Itoa(request.DiskCacheMaxSizeMB),
		"performance_setting.disk_cache_path":            request.DiskCachePath,
		"performance_setting.monitor_enabled":            strconv.FormatBool(request.MonitorEnabled),
		"performance_setting.monitor_cpu_threshold":      strconv.Itoa(request.MonitorCPUThreshold),
		"performance_setting.monitor_memory_threshold":   strconv.Itoa(request.MonitorMemoryThreshold),
		"performance_setting.monitor_disk_threshold":     strconv.Itoa(request.MonitorDiskThreshold),
		"performance_setting.monitor_alert_enabled":      strconv.FormatBool(request.MonitorAlertEnabled),
		"performance_setting.monitor_telegram_bot_token": request.MonitorTelegramBotToken,
		"performance_setting.monitor_telegram_chat_id":   request.MonitorTelegramChatID,
	}
	if request.ChannelAlertEnabled != nil {
		values["performance_setting.channel_alert_enabled"] = strconv.FormatBool(channelAlerts)
	}
	if request.PoolAlerts != nil {
		encoded, err := common.Marshal(alerts)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		values["performance_setting.pool_alerts"] = string(encoded)
	}
	if err := model.UpdateOptionsBulk(values); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "option.performance.update", map[string]any{"keys": len(values)})
	c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
}

func UpdatePasskeyDomains(c *gin.Context) {
	var request struct {
		RPID                *string `json:"rp_id"`
		LegacyRPIDs         *string `json:"legacy_rp_ids"`
		Origins             *string `json:"origins"`
		Preview             bool    `json:"preview"`
		RemovalConfirmation string  `json:"removal_confirmation"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.RPID == nil || request.LegacyRPIDs == nil || request.Origins == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	change, err := model.UpdatePasskeyDomainOptions(map[string]string{
		"passkey.rp_id": *request.RPID, "passkey.legacy_rp_ids": *request.LegacyRPIDs, "passkey.origins": *request.Origins,
	}, request.Preview, request.RemovalConfirmation)
	if err != nil {
		writePasskeyDomainSettingsError(c, err)
		if !request.Preview {
			recordPasskeyDomainAudit(c, change, request.RemovalConfirmation != "", err)
		}
		return
	}
	if !request.Preview {
		recordPasskeyDomainAudit(c, change, request.RemovalConfirmation != "", nil)
	}
	common.ApiSuccess(c, change)
}

func writePasskeyDomainSettingsError(c *gin.Context, err error) {
	var removal *model.PasskeyDomainRemovalError
	if errors.As(err, &removal) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Review the affected Passkeys and confirm the domain removal. If the settings or impact have changed, confirmation is required again."), gin.H{
			"code": "PASSKEY_RP_ID_REMOVAL_CONFIRMATION_REQUIRED",
			"data": removal.Change,
		})
		return
	}
	if errors.Is(err, system_setting.ErrPasskeyRPIDInvalid) {
		writeSecurityOperationError(c, err)
		return
	}
	common.ApiError(c, err)
}

func UpdateOption(c *gin.Context) {
	var option OptionUpdateRequest
	err := common.DecodeJson(c.Request.Body, &option)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	switch option.Value.(type) {
	case bool:
		option.Value = common.Interface2String(option.Value.(bool))
	case float64:
		option.Value = common.Interface2String(option.Value.(float64))
	case int:
		option.Value = common.Interface2String(option.Value.(int))
	default:
		option.Value = fmt.Sprintf("%v", option.Value)
	}
	switch option.Key {
	case "QuotaForInviter", "QuotaForInvitee":
		if isPositiveOptionValue(option.Value.(string)) && !operation_setting.IsPaymentComplianceConfirmed() {
			common.ApiErrorT(c, "Payment, redemption, subscription, and invitation reward features are disabled. The administrator must confirm compliance terms before enabling them.")
			return
		}
	default:
		if isPaymentComplianceOptionKey(option.Key) {
			common.ApiErrorT(c, "Compliance confirmation fields cannot be changed through the general settings API")
			return
		}
	}
	if option.Key == "ApiPublicAddress" {
		address, err := system_setting.NormalizeAPIPublicAddress(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		option.Value = address
	}
	if option.Key == "TaskPublicAddress" && option.Value.(string) != "" {
		if err := service.ValidateTaskArtifactBaseURL(option.Value.(string)); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	if option.Key == "performance_setting.pool_alerts" {
		// Persist the policy together with its validated Telegram destination.
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if option.Key == "performance_setting.monitor_alert_enabled" ||
		option.Key == "performance_setting.channel_alert_enabled" ||
		option.Key == "performance_setting.monitor_telegram_bot_token" ||
		option.Key == "performance_setting.monitor_telegram_chat_id" {
		setting := performance_setting.GetPerformanceSettingSnapshot()
		enabled := setting.MonitorAlertEnabled
		channelAlerts := setting.ChannelAlertEnabled
		botToken := setting.MonitorTelegramBotToken
		chatID := setting.MonitorTelegramChatID
		if option.Key == "performance_setting.monitor_alert_enabled" || option.Key == "performance_setting.channel_alert_enabled" {
			parsed, parseErr := strconv.ParseBool(option.Value.(string))
			if parseErr != nil {
				common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
				return
			}
			if option.Key == "performance_setting.channel_alert_enabled" {
				channelAlerts = parsed
			} else {
				enabled = parsed
			}
		} else if option.Key == "performance_setting.monitor_telegram_bot_token" {
			botToken = strings.TrimSpace(option.Value.(string))
			option.Value = botToken
		} else {
			chatID = strings.TrimSpace(option.Value.(string))
			option.Value = chatID
		}
		if err := service.ValidateSystemMetricAlertSettings(enabled || channelAlerts || setting.PoolAlerts.Any(), botToken, chatID); err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
			return
		}
	}
	switch option.Key {
	case "payment_setting.epusdt_enabled":
		if option.Value == "true" && (!operation_setting.IsPaymentComplianceConfirmed() || !isEpusdtWebhookConfigured()) {
			common.ApiErrorT(c, "Configure the epusdt gateway and confirm payment compliance before enabling it")
			return
		}
	case "GitHubOAuthEnabled":
		if option.Value == "true" && (strings.TrimSpace(common.GitHubClientId) == "" || strings.TrimSpace(common.GitHubClientSecret) == "") {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "GitHub OAuth"})
			return
		}
	case "discord.enabled":
		if option.Value == "true" && system_setting.GetDiscordSettings().ClientId == "" {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "Discord OAuth"})
			return
		}
	case "oidc.enabled":
		if option.Value == "true" && (strings.TrimSpace(system_setting.GetOIDCSettings().ClientId) == "" || strings.TrimSpace(system_setting.GetOIDCSettings().ClientSecret) == "") {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "OIDC"})
			return
		}
	case "LinuxDOOAuthEnabled":
		if option.Value == "true" && common.LinuxDOClientId == "" {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "LinuxDO OAuth"})
			return
		}
	case "EmailDomainRestrictionEnabled":
		if option.Value == "true" && len(common.EmailDomainWhitelist) == 0 {
			common.ApiErrorT(c, "Cannot enable the email domain restriction. Enter the allowed email domains first.")
			return
		}
	case "WeChatAuthEnabled":
		if option.Value == "true" {
			if strings.TrimSpace(common.WeChatAccountQRCodeImageURL) == "" {
				common.ApiErrorT(c, "Cannot enable WeChat login. Enter the QR code image URL first.")
				return
			}
			switch common.WeChatAuthMode {
			case "builtin":
				if strings.TrimSpace(common.WeChatAppID) == "" || strings.TrimSpace(common.WeChatCallbackToken) == "" {
					common.ApiErrorT(c, "Cannot enable WeChat login. Enter the built-in callback settings first.")
					return
				}
				if _, err := decodeWeChatEncodingAESKey(common.WeChatEncodingAESKey); err != nil {
					common.ApiErrorT(c, "Cannot enable WeChat login. Enter a valid 43-character EncodingAESKey first.")
					return
				}
			case "external":
				if strings.TrimSpace(common.WeChatServerAddress) == "" || strings.TrimSpace(common.WeChatServerToken) == "" {
					common.ApiErrorT(c, "Cannot enable WeChat login. Enter the external WeChat server settings first.")
					return
				}
			default:
				common.ApiErrorT(c, "Cannot enable WeChat login. Select a valid WeChat authentication mode first.")
				return
			}
		}
	case "TurnstileCheckEnabled":
		if option.Value == "true" && (strings.TrimSpace(common.TurnstileSiteKey) == "" || strings.TrimSpace(common.TurnstileSecretKey) == "") {
			common.ApiErrorT(c, "Cannot enable Turnstile verification. Enter the Turnstile settings first.")
			return
		}
	case "TelegramOAuthEnabled":
		if option.Value == "true" && !system_setting.GetTelegramSettings().IsConfigured() {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"code":    "TELEGRAM_OAUTH_NOT_CONFIGURED",
				"message": "Telegram OAuth is not configured or enabled. Please contact your administrator.",
			})
			return
		}
	case "theme.frontend":
		if option.Value != "default" {
			common.ApiErrorT(c, "The Classic frontend has been removed. The theme can only be set to default")
			return
		}
	case "GroupRatio":
		err = ratio_setting.CheckGroupRatio(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "gemini.safety_settings":
		err = model_setting.ValidateGeminiSafetySettings(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "claude.default_max_tokens":
		err = model_setting.ValidateClaudeDefaultMaxTokens(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case operation_setting.ToolPriceOptionKey:
		err = operation_setting.ValidateToolPricesJSON(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "ImageRatio":
		err = ratio_setting.UpdateImageRatioByJSONString(option.Value.(string))
		if err != nil {
			common.ApiErrorT(c, "Failed to set the image ratio: {{error}}", map[string]any{"error": err.Error()})
			return
		}
	case "AudioRatio":
		err = ratio_setting.UpdateAudioRatioByJSONString(option.Value.(string))
		if err != nil {
			common.ApiErrorT(c, "Failed to set the audio ratio: {{error}}", map[string]any{"error": err.Error()})
			return
		}
	case "AudioCompletionRatio":
		err = ratio_setting.UpdateAudioCompletionRatioByJSONString(option.Value.(string))
		if err != nil {
			common.ApiErrorT(c, "Failed to set the audio completion ratio: {{error}}", map[string]any{"error": err.Error()})
			return
		}
	case "CreateCacheRatio":
		err = ratio_setting.UpdateCreateCacheRatioByJSONString(option.Value.(string))
		if err != nil {
			common.ApiErrorT(c, "Failed to set the cache creation ratio: {{error}}", map[string]any{"error": err.Error()})
			return
		}
	case "ModelRequestRateLimitGroup":
		err = setting.CheckModelRequestRateLimitGroup(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "AutomaticDisableStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "AutomaticRetryStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "billing_setting.billing_expr":
		expressions := make(map[string]string)
		if err = common.UnmarshalJsonStr(option.Value.(string), &expressions); err != nil {
			common.ApiErrorT(c, "Billing expressions must be a JSON object mapping models to expressions: {{error}}", map[string]any{"error": err.Error()})
			return
		}
		models := make([]string, 0, len(expressions))
		for modelName := range expressions {
			models = append(models, modelName)
		}
		sort.Strings(models)
		storedVariants := billing_setting.GetPluginBillingExprCopy()
		for _, modelName := range models {
			variants := make(map[string]any)
			for key, expression := range storedVariants {
				if plugin, name, ok := billing_setting.SplitPluginBillingExprKey(key); ok && name == modelName {
					variants[plugin] = expression
				}
			}
			err = model.ValidateModelPricing(modelName, model.PricingValues{
				"billing_setting.billing_expr":          expressions[modelName],
				billing_setting.PluginBillingExprOption: variants,
			})
			if err != nil {
				common.ApiErrorT(c, "Invalid billing expression for model {{model}}: {{error}}", map[string]any{"model": modelName, "error": err.Error()})
				return
			}
		}
	case billing_setting.PluginBillingExprOption:
		var expressions map[string]string
		if err = common.UnmarshalJsonStr(option.Value.(string), &expressions); err != nil || expressions == nil {
			common.ApiErrorMsg(c, "plugin billing expressions must be a JSON object")
			return
		}
		for key, expression := range expressions {
			plugin, name, valid := billing_setting.SplitPluginBillingExprKey(key)
			if !valid {
				common.ApiErrorMsg(c, "invalid plugin billing expression key: "+key)
				return
			}
			if err = model.ValidateModelPricing(name, model.PricingValues{
				billing_setting.PluginBillingExprOption: map[string]any{plugin: expression},
			}); err != nil {
				common.ApiError(c, err)
				return
			}
		}
	case "console_setting.api_info":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "ApiInfo")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.announcements":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "Announcements")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.faq":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "FAQ")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.uptime_kuma_groups":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "UptimeKumaGroups")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	if model.IsPasskeyDomainOption(option.Key) {
		change, updateErr := model.UpdatePasskeyDomainOptions(map[string]string{option.Key: option.Value.(string)}, false, "")
		if updateErr != nil {
			writePasskeyDomainSettingsError(c, updateErr)
			recordPasskeyDomainAudit(c, change, false, updateErr)
			return
		}
		recordPasskeyDomainAudit(c, change, false, nil)
		common.ApiSuccess(c, change)
		return
	}
	err = model.UpdateOption(option.Key, option.Value.(string))
	if err != nil {
		if errors.Is(err, system_setting.ErrPasskeyRPIDInvalid) {
			writeSecurityOperationError(c, err)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	// 出于安全考虑只记录被修改的配置项名称，不记录配置值（可能含密钥等敏感信息）。
	recordManageAudit(c, "option.update", map[string]any{
		"key": option.Key,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}
