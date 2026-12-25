package service

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/require"
)

type telegramAlertTestTransport func(*http.Request) (*http.Response, error)

func (transport telegramAlertTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestTelegramAlertRequestAndFailureHandling(t *testing.T) {
	const token = "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZ_123456789"
	originalClient := httpClient
	originalWorkerURL := system_setting.WorkerUrl
	system_setting.WorkerUrl = ""
	t.Cleanup(func() {
		httpClient = originalClient
		system_setting.WorkerUrl = originalWorkerURL
	})
	for _, test := range []struct {
		name           string
		response       string
		transportError bool
		wantError      bool
	}{
		{name: "rate limited", response: `{"ok":false,"error_code":429,"parameters":{"retry_after":7}}`, wantError: true},
		{name: "success", response: `{"ok":true}`},
		{name: "API rejection", response: `{"ok":false,"error_code":400,"description":"chat not found"}`, wantError: true},
		{name: "invalid response", response: `not json`, wantError: true},
		{name: "transport secret redaction", transportError: true, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			httpClient = &http.Client{Transport: telegramAlertTestTransport(func(request *http.Request) (*http.Response, error) {
				require.Equal(t, "api.telegram.org", request.URL.Host)
				require.Equal(t, "/bot"+token+"/sendMessage", request.URL.Path)
				require.Equal(t, http.MethodPost, request.Method)
				deadline, ok := request.Context().Deadline()
				require.True(t, ok)
				require.LessOrEqual(t, time.Until(deadline), telegramAlertTimeout)
				var payload telegramMessagePayload
				require.NoError(t, common.DecodeJson(request.Body, &payload))
				require.Equal(t, "-1001234567890", payload.ChatID)
				require.Equal(t, "test alert", payload.Text)
				if test.transportError {
					return nil, fmt.Errorf("failed endpoint %s", request.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(test.response)), Header: make(http.Header)}, nil
			})}
			err := sendTelegramText(token, "-1001234567890", "test alert")
			if test.wantError {
				require.Error(t, err)
				require.NotContains(t, err.Error(), token)
				if test.name == "rate limited" || test.transportError {
					var retry *telegramTemporaryError
					require.ErrorAs(t, err, &retry)
					if test.name == "rate limited" {
						require.Equal(t, 7*time.Second, retry.retryAfter)
					}
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestInvalidSystemMetricSnapshotDoesNotWriteHistory(t *testing.T) {
	// No DB fixture is needed: invalid snapshots must return before any write.
	require.NoError(t, recordSystemMetricSample("invalid-node", 120, common.SystemResourceSnapshot{}))
}

func TestAggregateSystemMetrics(t *testing.T) {
	metrics := []model.SystemMetric{
		{SampledAt: 120, CPUUsage: 10, MemoryUsage: 20, StorageUsage: 30},
		{SampledAt: 180, CPUUsage: 30, MemoryUsage: 40, StorageUsage: 50},
		{SampledAt: 720, CPUUsage: 60, MemoryUsage: 70, StorageUsage: 80},
	}

	points := aggregateSystemMetrics(metrics, 600)
	require.Len(t, points, 2)
	require.Equal(t, int64(0), points[0].SampledAt)
	require.Equal(t, 20.0, points[0].CPUUsage)
	require.Equal(t, 30.0, points[0].MemoryUsage)
	require.Equal(t, 40.0, points[0].StorageUsage)
	require.Equal(t, int64(600), points[1].SampledAt)
}

func TestValidateTelegramAlertCredentials(t *testing.T) {
	const token = "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZ_123456789"
	require.NoError(t, ValidateTelegramBotToken(token))
	require.Error(t, ValidateTelegramBotToken("not-a-token"))
	require.NoError(t, ValidateTelegramChatID("-1001234567890"))
	require.NoError(t, ValidateTelegramChatID("@token_gate_alerts"))
	require.Error(t, ValidateTelegramChatID("invalid chat"))
}

func TestValidateSystemMetricAlertSettings(t *testing.T) {
	const token = "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZ_123456789"
	require.NoError(t, ValidateSystemMetricAlertSettings(false, "", ""))
	require.Error(t, ValidateSystemMetricAlertSettings(true, "", "-1001234567890"))
	require.Error(t, ValidateSystemMetricAlertSettings(true, token, ""))
	require.NoError(t, ValidateSystemMetricAlertSettings(true, token, "-1001234567890"))
	require.Error(t, ValidateSystemMetricAlertSettings(true, "invalid", "-1001234567890"))
}

func TestSystemMetricAlertDebounceAndRecovery(t *testing.T) {
	originalSetting := performance_setting.GetPerformanceSettingSnapshot()
	originalSender := sendSystemMetricTelegramText
	t.Cleanup(func() {
		require.NoError(t, performance_setting.UpdateFromMap(map[string]string{
			"monitor_alert_enabled":      strconv.FormatBool(originalSetting.MonitorAlertEnabled),
			"monitor_telegram_bot_token": originalSetting.MonitorTelegramBotToken,
			"monitor_telegram_chat_id":   originalSetting.MonitorTelegramChatID,
			"monitor_cpu_threshold":      strconv.Itoa(originalSetting.MonitorCPUThreshold),
			"monitor_memory_threshold":   strconv.Itoa(originalSetting.MonitorMemoryThreshold),
			"monitor_disk_threshold":     strconv.Itoa(originalSetting.MonitorDiskThreshold),
		}))
		sendSystemMetricTelegramText = originalSender
		resetSystemMetricAlertState("node-alert-test")
	})

	require.NoError(t, performance_setting.UpdateFromMap(map[string]string{
		"monitor_alert_enabled":      "true",
		"monitor_telegram_bot_token": "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZ_123456789",
		"monitor_telegram_chat_id":   "-1001234567890",
		"monitor_cpu_threshold":      "90",
		"monitor_memory_threshold":   "90",
		"monitor_disk_threshold":     "95",
	}))

	messages := make([]string, 0, 2)
	sendSystemMetricTelegramText = func(_ string, _ string, message string) error {
		messages = append(messages, message)
		return nil
	}

	breached := common.SystemResourceSnapshot{Status: common.SystemStatus{CPUUsage: 91, MemoryUsage: 50, DiskUsage: 50}}
	for range systemMetricAlertConsecutiveSamples - 1 {
		require.NoError(t, evaluateSystemMetricAlert("node-alert-test", breached))
	}
	require.Empty(t, messages)
	require.NoError(t, evaluateSystemMetricAlert("node-alert-test", breached))
	require.Len(t, messages, 1)
	require.Contains(t, messages[0], "Token AI Gate")

	require.NoError(t, evaluateSystemMetricAlert("node-alert-test", breached))
	require.Len(t, messages, 1)

	recovered := common.SystemResourceSnapshot{Status: common.SystemStatus{CPUUsage: 20, MemoryUsage: 30, DiskUsage: 40}}
	require.NoError(t, evaluateSystemMetricAlert("node-alert-test", recovered))
	require.Len(t, messages, 1)
	require.NoError(t, evaluateSystemMetricAlert("node-alert-test", recovered))
	require.Len(t, messages, 2)
	require.Contains(t, messages[1], "Token AI Gate")
}

func TestChannelAlertsAreIndependentAndRedactUpstreamErrors(t *testing.T) {
	settings := performance_setting.PerformanceSetting{MonitorTelegramBotToken: "test-bot", MonitorTelegramChatID: "-123"}
	var messages []string
	send := func(token, chat, text string) error {
		require.Equal(t, "test-bot", token)
		require.Equal(t, "-123", chat)
		messages = append(messages, text)
		return nil
	}
	alert := channelAlert{id: 42, token: "test-bot", chatID: "-123", text: channelAlertText(42, "GPT\nA", common.ChannelStatusAutoDisabled, "status_code=503, private request")}
	queue := channelAlertQueue{events: make(chan channelAlert, 2)}
	deliver := func() {
		_, err := queue.sendBatch(alert, func() performance_setting.PerformanceSetting { return settings }, send, func(time.Duration) { t.Fatal("unexpected retry") })
		require.NoError(t, err)
	}
	settings.MonitorAlertEnabled = true
	deliver()
	require.Empty(t, messages)
	settings.MonitorAlertEnabled = false
	settings.ChannelAlertEnabled = true
	deliver()
	require.Len(t, messages, 1)
	require.Contains(t, messages[0], "已自动禁用")
	require.Contains(t, messages[0], "#42 GPT A")
	require.Contains(t, messages[0], "HTTP 503")
	require.NotContains(t, messages[0], "private request")
	alert.text = channelAlertText(42, "GPT A", common.ChannelStatusEnabled, "")
	deliver()
	require.Len(t, messages, 2)
	require.Contains(t, messages[1], "已恢复")
	settings.MonitorTelegramChatID = "-999"
	deliver()
	require.Len(t, messages, 2)
	require.NotContains(t, channelAlertText(42, "GPT", common.ChannelStatusAutoDisabled, "secret"), "secret")
}

func TestPoolAlertsCooldownAndSwitches(t *testing.T) {
	require.NoError(t, i18n.Init())
	cfg := performance_setting.DefaultPoolAlerts()
	cfg.Sources = "A=1,2\nB=2"
	require.False(t, cfg.Prepare())
	cfg.Sources = "A=1,2\nB=3"
	require.True(t, cfg.Prepare())
	cfg.Opened, cfg.Recovered = true, true
	settings := performance_setting.PerformanceSetting{PoolAlerts: cfg, MonitorTelegramBotToken: "test", MonitorTelegramChatID: "-1"}
	q := channelAlertQueue{events: make(chan channelAlert, 4)}
	var d poolCooldown
	a := perfmetrics.PoolAlert{PoolKey: perfmetrics.PoolKey{Group: "vip", Model: "chat"}, ID: 11, Kind: performance_setting.PoolOpened}
	d.enqueue(a, "", settings, 0, &q)
	d.enqueue(a, "", settings, 899, &q)
	require.Len(t, q.events, 1)
	a.Kind = performance_setting.PoolRecovered
	d.enqueue(a, "", settings, 1, &q)
	a.Kind = performance_setting.PoolOpened
	d.enqueue(a, "", settings, 2, &q)
	require.Len(t, q.events, 3)
	alert, n := q.batch(<-q.events)
	require.Equal(t, 1, n)
	require.Contains(t, alert.text, "#11")
	require.Contains(t, alert.text, "vip")
	require.NotContains(t, alert.text, "channel.pool_")
	require.True(t, alert.matches(settings))
	settings.PoolAlerts.Opened = false
	require.False(t, alert.matches(settings))
	require.NotNil(t, q.pending)
	require.True(t, q.pending.matches(settings))
	settings.MonitorTelegramChatID = "-2"
	require.False(t, q.pending.matches(settings))
}

func TestPoolAlertDeliveryReceipts(t *testing.T) {
	require.NoError(t, i18n.Init())
	cfg := performance_setting.DefaultPoolAlerts()
	cfg.Opened, cfg.Recovered = true, true
	settings := performance_setting.PerformanceSetting{PoolAlerts: cfg, MonitorTelegramBotToken: "test", MonitorTelegramChatID: "-123"}
	snapshot := func() performance_setting.PerformanceSetting { return settings }
	q := channelAlertQueue{events: make(chan channelAlert, 4)}
	var d poolCooldown
	a := perfmetrics.PoolAlert{Kind: performance_setting.PoolOpened, ID: 1}
	enqueue := func(id int, now int64) { a.ID = id; d.enqueue(a, "", settings, now, &q) }
	for _, id := range []int{1, 2} {
		enqueue(id, 0)
		enqueue(id, 9999)
	}
	batch, count := q.batch(<-q.events)
	require.Equal(t, 2, count)
	sent, err := q.sendBatch(batch, snapshot, func(_, _, _ string) error { return fmt.Errorf("unavailable") }, nil)
	require.Error(t, err)
	require.False(t, sent)
	for _, id := range []int{1, 2} {
		enqueue(id, 1)
	}
	require.Len(t, q.events, 2)
	for _, item := range batch.items {
		require.False(t, item.receipt.current())
	}
	batch, count = q.batch(<-q.events)
	require.Equal(t, 2, count)
	sent, err = q.sendBatch(batch, snapshot, func(_, _, _ string) error { return nil }, nil)
	require.NoError(t, err)
	require.True(t, sent)
	now := time.Now().Unix()
	for _, id := range []int{1, 2} {
		enqueue(id, now+30)
	}
	require.Empty(t, q.events)
	settings.PoolAlerts.Recovered = false
	a.Kind = performance_setting.PoolRecovered
	enqueue(1, now+31)
	require.Empty(t, q.events)
	a.Kind = performance_setting.PoolOpened
	enqueue(1, now+32)
	require.Len(t, q.events, 1)
	old := <-q.events
	settings.MonitorTelegramChatID = "-456"
	sent, err = q.sendBatch(old, snapshot, func(_, _, _ string) error { t.Fatal("changed destination"); return nil }, nil)
	require.NoError(t, err)
	require.False(t, sent)
	require.False(t, old.receipt.state.pending)
	enqueue(1, now+33)
	require.Len(t, q.events, 1)
}

func TestPoolAlertSingleInterruptedByEmptyPool(t *testing.T) {
	require.NoError(t, i18n.Init())
	cfg := performance_setting.DefaultPoolAlerts()
	cfg.Single = true
	settings := performance_setting.PerformanceSetting{PoolAlerts: cfg, MonitorTelegramBotToken: "test", MonitorTelegramChatID: "-123"}
	var d poolCooldown
	q := channelAlertQueue{events: make(chan channelAlert, 4)}
	a := perfmetrics.PoolAlert{Kind: performance_setting.PoolSingle, ID: 7}
	d.enqueue(a, "scope", settings, 0, &q)
	first := <-q.events
	d.interruptSingle(a.PoolKey, "scope")
	require.False(t, first.receipt.current())
	require.Empty(t, q.events)
	d.enqueue(a, "scope", settings, 1, &q)
	require.Len(t, q.events, 1)
	d.interruptSingle(a.PoolKey, "scope")
	a.Healthy = true
	d.enqueue(a, "scope", settings, 2, &q)
	require.Len(t, q.events, 2)
}

func TestPoolAlertPairedRecoveries(t *testing.T) {
	require.NoError(t, i18n.Init())
	cfg := performance_setting.DefaultPoolAlerts()
	cfg.Empty, cfg.Single, cfg.Success, cfg.Latency, cfg.LowMargin, cfg.Loss = true, true, true, true, true, true
	settings := performance_setting.PerformanceSetting{PoolAlerts: cfg, MonitorTelegramBotToken: "test", MonitorTelegramChatID: "-123"}
	for _, kind := range []performance_setting.PoolAlertKind{performance_setting.PoolEmpty, performance_setting.PoolSingle, performance_setting.PoolSuccess, performance_setting.PoolLatency, performance_setting.PoolLoss} {
		t.Run(string(kind), func(t *testing.T) {
			var d poolCooldown
			q := channelAlertQueue{events: make(chan channelAlert, 8)}
			a := perfmetrics.PoolAlert{Kind: kind, Count: 20, Successes: 20, Healthy: true, Sequence: 1}
			a.Margin = common.GetPointer(0.2)
			d.enqueue(a, "", settings, 0, &q)
			require.Empty(t, q.events)
			a.Healthy, a.Sequence = false, 2
			d.enqueue(a, "", settings, 1, &q)
			require.Len(t, q.events, 1)
			first := <-q.events
			if kind == performance_setting.PoolLoss {
				a.Kind = performance_setting.PoolLowMargin
			}
			a.Healthy, a.Sequence = true, 3
			d.enqueue(a, "", settings, 2, &q)
			d.enqueue(a, "", settings, 3, &q)
			require.Len(t, q.events, 1)
			recovery := <-q.events
			require.NotContains(t, recovery.text, "channel.pool_")
			require.NotEqual(t, first.text, recovery.text)
			require.False(t, first.receipt.current())
			first.receipt.finish(first, &q, true, false)
			require.True(t, recovery.receipt.state.pending)
			a.Healthy, a.Sequence = false, 2
			d.enqueue(a, "", settings, 4, &q)
			require.Empty(t, q.events)
			a.Sequence = 4
			d.enqueue(a, "", settings, 5, &q)
			require.Len(t, q.events, 1)
		})
	}
}

func TestChannelAlertBatchAndBackoff(t *testing.T) {
	q := channelAlertQueue{events: make(chan channelAlert, 2)}
	settings := performance_setting.PerformanceSetting{ChannelAlertEnabled: true, MonitorTelegramBotToken: "test", MonitorTelegramChatID: "-123"}
	snapshot := func() performance_setting.PerformanceSetting { return settings }
	event := channelAlert{token: "test", chatID: "-123", text: "disabled"}
	q.enqueue(event)
	event.text = "recovered"
	q.enqueue(event)
	q.enqueue(event)
	require.EqualValues(t, 1, q.overflow.Load())
	alert, count := q.batch(<-q.events)
	require.Equal(t, 2, count)
	require.Equal(t, "disabled\n\nrecovered", alert.text)
	require.EqualValues(t, 1, q.merged.Load())
	var waits []time.Duration
	pause := func(d time.Duration) { waits = append(waits, d) }
	calls := 0
	send := func(_, _, _ string) error {
		calls++
		if calls == 1 {
			return &telegramTemporaryError{retryAfter: 5 * time.Second}
		}
		if calls == 2 {
			return &telegramTemporaryError{}
		}
		return nil
	}
	sent, err := q.sendBatch(alert, snapshot, send, pause)
	require.NoError(t, err)
	require.True(t, sent)
	require.Equal(t, []time.Duration{5 * time.Second, 2 * time.Second}, waits)
	require.EqualValues(t, 2, q.retries.Load())
	calls = 0
	sent, err = q.sendBatch(alert, snapshot, send, func(time.Duration) { settings.ChannelAlertEnabled = false })
	require.NoError(t, err)
	require.False(t, sent)
	require.Equal(t, 1, calls)
	settings.ChannelAlertEnabled = true
	for _, temporary := range []bool{true, false} {
		calls = 0
		sent, err = q.sendBatch(alert, snapshot, func(_, _, _ string) error {
			calls++
			if temporary {
				return &telegramTemporaryError{}
			}
			return fmt.Errorf("permanent")
		}, pause)
		require.Error(t, err)
		require.False(t, sent)
		if temporary {
			require.Equal(t, 3, calls)
		} else {
			require.Equal(t, 1, calls)
		}
	}
}
