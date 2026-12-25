package service

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/performance_setting"
)

// Each instance groups bursts before sending. Never block relay work on Telegram.
type channelAlert struct {
	kind          performance_setting.PoolAlertKind
	id            int
	text          string
	token, chatID string
	receipt       *poolReceipt
	items         []channelAlert
	suffix        string
}

type ChannelAlertStats struct {
	Pending  int    `json:"pending"`
	Overflow uint64 `json:"overflow"`
	Failed   uint64 `json:"failed"`
	Retries  uint64 `json:"retries"`
	Merged   uint64 `json:"merged"`
}

type channelAlertQueue struct {
	// Only the single consumer accesses pending. Keep unlike alert kinds
	// separate so each is rechecked against its own switch before delivery.
	pending                           *channelAlert
	events                            chan channelAlert
	overflow, failed, retries, merged atomic.Uint64
}

var channelAlerts = channelAlertQueue{events: make(chan channelAlert, 2048)}
var startChannelAlerts sync.Once

func GetChannelAlertStats() ChannelAlertStats {
	q := &channelAlerts
	return ChannelAlertStats{Pending: len(q.events), Overflow: q.overflow.Load(), Failed: q.failed.Load(), Retries: q.retries.Load(), Merged: q.merged.Load()}
}

func queueChannelAlert(id int, name string, status int, reason string) {
	settings := performance_setting.GetPerformanceSettingSnapshot()
	if !settings.ChannelAlertEnabled {
		return
	}
	startChannelAlerts.Do(func() { go channelAlerts.run() })
	channelAlerts.enqueue(channelAlert{
		id: id, token: settings.MonitorTelegramBotToken, chatID: settings.MonitorTelegramChatID,
		text: channelAlertText(id, name, status, reason),
	})
}

func (q *channelAlertQueue) enqueue(event channelAlert) bool {
	select {
	case q.events <- event:
		return true
	default:
		total := q.overflow.Add(1)
		if total == 1 || total%100 == 0 {
			common.SysLog(common.LogText("Telegram channel alert queue full: dropped=%d", total))
		}
		return false
	}
}

func (q *channelAlertQueue) run() {
	var reported uint64
	for {
		var first channelAlert
		if q.pending != nil {
			first, q.pending = *q.pending, nil
		} else {
			first = <-q.events
		}
		time.Sleep(500 * time.Millisecond)
		batch, count := q.batch(first)
		total := q.overflow.Load()
		if total > reported {
			batch.suffix = fmt.Sprintf("\n⚠️ 队列已满，另有 %d 条变更未入队，请核对渠道状态。", total-reported)
		}
		sent, err := q.sendBatch(batch, performance_setting.GetPerformanceSettingSnapshot, sendTelegramText, time.Sleep)
		if err != nil {
			q.failed.Add(uint64(count))
			common.SysLog(common.LogText("failed to send Telegram channel alert: channel_id=%d, error=%v", batch.id, err))
		}
		if sent {
			reported = total
		}
	}
}

// Keep the sequence of disable and recovery events. Eight bounded entries
// fit within Telegram's text limit even for names with supplementary characters.
func (q *channelAlertQueue) batch(first channelAlert) (channelAlert, int) {
	items := []channelAlert{first}
	limit := 8
	if first.kind != "" {
		limit = 4
	}
	for len(items) < limit && len(q.events) > 0 {
		next := <-q.events
		if next.kind != first.kind || next.token != first.token || next.chatID != first.chatID {
			q.pending = &next
			break
		}
		items = append(items, next)
	}
	if len(items) > 1 {
		q.merged.Add(uint64(len(items) - 1))
		first.items = items
		first.text = joinedAlerts(items)
	}
	return first, len(items)
}

func joinedAlerts(items []channelAlert) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, item.text)
	}
	return strings.Join(parts, "\n\n")
}

func (q *channelAlertQueue) sendBatch(alert channelAlert, snapshot func() performance_setting.PerformanceSetting, send func(string, string, string) error, pause func(time.Duration)) (sent bool, err error) {
	items := alert.items
	if len(items) == 0 {
		items = []channelAlert{alert}
	}
	defer func() {
		for _, item := range items {
			if item.receipt != nil {
				item.receipt.finish(item, q, sent, err != nil)
			}
		}
	}()
	for attempt := 0; ; attempt++ {
		settings := snapshot()
		if !alert.matches(settings) {
			return false, nil
		}
		// Keep first deliveries in order, but never retry superseded states.
		if alert.kind != "" {
			items = slices.DeleteFunc(items, func(item channelAlert) bool {
				return item.receipt != nil && (attempt > 0 || item.receipt.retry) && !item.receipt.current()
			})
			if len(items) == 0 {
				return false, nil
			}
			alert.text = joinedAlerts(items)
		}
		if attempt > 0 {
			q.retries.Add(1)
		}
		err = send(alert.token, alert.chatID, alert.text+alert.suffix)
		if err == nil {
			return true, nil
		}
		var temporary *telegramTemporaryError
		if attempt >= 2 || !errors.As(err, &temporary) {
			return false, err
		}
		pause(max(time.Second<<attempt, temporary.retryAfter))
	}
}

func (alert channelAlert) matches(settings performance_setting.PerformanceSetting) bool {
	enabled := settings.ChannelAlertEnabled
	if alert.kind != "" {
		enabled = settings.PoolAlerts.Enabled(alert.kind)
	}
	return enabled && alert.token == settings.MonitorTelegramBotToken && alert.chatID == settings.MonitorTelegramChatID
}

func channelAlertText(id int, name string, status int, reason string) string {
	title := "🟢 渠道已恢复"
	detail := ""
	if status == common.ChannelStatusAutoDisabled {
		title = "🔴 渠道已自动禁用"
		// Never forward raw provider errors. They can contain keys or request data.
		cause := "触发自动禁用规则，请在渠道管理中查看详情"
		if reason == "Insufficient balance" {
			cause = "上游余额不足"
		} else if value, ok := strings.CutPrefix(reason, "status_code="); ok {
			value, _, _ = strings.Cut(value, ",")
			if code, err := strconv.Atoi(value); err == nil && code >= 100 && code <= 599 {
				cause = fmt.Sprintf("HTTP %d", code)
			}
		}
		detail = "\n原因：" + cause
	}
	name = strings.Join(strings.Fields(name), " ")
	return fmt.Sprintf("Token AI Gate · %s\n渠道：#%d %.100s%s\n时间：%s", title, id, name, detail, time.Now().Format("2006-01-02 15:04:05 MST"))
}
