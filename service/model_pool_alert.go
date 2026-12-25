package service

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/i18n"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	ps "github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/gin-gonic/gin"
)

const poolInventoryKey = "model_pool_inventory"

func watchPool(c *gin.Context) bool {
	cfg := ps.GetPerformanceSettingSnapshot().PoolAlerts
	_, eligible := c.Get(modelPoolKey)
	return eligible && (cfg.Empty || cfg.Single) && perf_metrics_setting.GetSetting().Enabled
}

func NotifyModelPoolAttempt(c *gin.Context, events []perfmetrics.PoolAlert) {
	for _, event := range events {
		queuePoolAlert(event, "")
	}
	if value, ok := c.Get(poolInventoryKey); ok {
		watchedPools.notify(value.(inventoryKey))
	}
}

type alertKey struct {
	perfmetrics.PoolKey
	channel int
	kind    ps.PoolAlertKind
	scope   string
}

type poolNotice struct {
	kind                           ps.PoolAlertKind
	healthy, pending, sent, silent bool
	interrupted                    bool
	sequence                       uint64
	last, seen                     int64
	chat                           string
}

type poolCooldown struct {
	mu     sync.Mutex
	states map[alertKey]*poolNotice
}

var poolNotices poolCooldown

// A receipt belongs to one delivery attempt. Replacing its state invalidates
// callbacks and delayed retries, even after an open/close/open sequence.
type poolReceipt struct {
	owner *poolCooldown
	key   alertKey
	state *poolNotice
	retry bool
}

func (r *poolReceipt) current() bool {
	r.owner.mu.Lock()
	defer r.owner.mu.Unlock()
	return r.owner.states[r.key] == r.state
}

// Bound outstanding timers even if Telegram or the queue stays unavailable.
var poolRetrySlots = make(chan struct{}, 256)

func (r *poolReceipt) finish(item channelAlert, q *channelAlertQueue, sent, failed bool) {
	d := r.owner
	d.mu.Lock()
	defer d.mu.Unlock()
	r.finishLocked(item, q, sent, failed)
}

func (r *poolReceipt) finishLocked(item channelAlert, q *channelAlertQueue, sent, failed bool) {
	d := r.owner
	if d.states[r.key] != r.state {
		return
	}
	r.state.pending = false
	if sent {
		r.state.sent, r.state.last = true, time.Now().Unix()
		return
	}
	if !failed || r.retry {
		return
	}
	select {
	case poolRetrySlots <- struct{}{}:
	default:
		return
	}
	time.AfterFunc(30*time.Second, func() {
		defer func() { <-poolRetrySlots }()
		if !item.matches(ps.GetPerformanceSettingSnapshot()) {
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.states[r.key] != r.state {
			return
		}
		item.receipt = &poolReceipt{owner: d, key: r.key, state: r.state, retry: true}
		r.state.pending = q.enqueue(item)
	})
}

// An empty pool or unknown provider mix cannot confirm redundancy.
// Cancel stale retries while preserving the incident for a later recovery.
func (d *poolCooldown) interruptSingle(pool perfmetrics.PoolKey, scope string) {
	key := alertKey{PoolKey: pool, kind: ps.PoolSingle, scope: scope}
	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.states[key]
	if prev == nil || prev.interrupted {
		return
	}
	if prev.healthy || !prev.sent && !prev.pending {
		delete(d.states, key)
		return
	}
	next := *prev
	next.interrupted, next.pending = true, false
	d.states[key] = &next
}

func (d *poolCooldown) enqueue(a perfmetrics.PoolAlert, scope string, cfg ps.PerformanceSetting, now int64, queue *channelAlertQueue) {
	if cfg.MonitorTelegramBotToken == "" || cfg.MonitorTelegramChatID == "" || len(a.Model) > 512 || len(a.Group) > 512 {
		return
	}
	key := alertKey{a.PoolKey, a.ID, a.Kind, scope}
	switch a.Kind {
	case ps.PoolSingle:
		key.channel = 0
	case ps.PoolRecovered:
		key.kind = ps.PoolOpened
	case ps.PoolLoss:
		key.kind = ps.PoolLowMargin
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.states[key]
	if prev != nil && a.Sequence != 0 && a.Sequence < prev.sequence {
		return
	}
	if prev != nil && prev.chat != cfg.MonitorTelegramChatID {
		prev = nil
	}
	// Margin recovery follows the switch that raised the last warning.
	if a.Healthy && prev != nil {
		a.Kind = prev.kind
	}
	same := prev != nil && !prev.interrupted && prev.kind == a.Kind && prev.healthy == a.Healthy
	if same {
		prev.sequence, prev.seen = a.Sequence, now
		if prev.silent || prev.pending || prev.sent && (a.Healthy || now-prev.last < int64(cfg.PoolAlerts.Cooldown)*60) {
			return
		}
	}
	enabled := cfg.PoolAlerts.Enabled(a.Kind)
	if !enabled && key.kind != ps.PoolOpened {
		return
	}
	if a.Healthy && (prev == nil || !prev.healthy && !prev.pending && !prev.sent && !prev.interrupted) {
		// Keep a sequence watermark so an out-of-order failure cannot reopen
		// an incident after a newer healthy observation.
		enabled = false
		if a.Sequence == 0 {
			delete(d.states, key)
			return
		}
	}
	if d.states == nil {
		d.states = make(map[alertKey]*poolNotice)
	}
	if len(d.states) >= 32768 && d.states[key] == nil {
		var oldest alertKey
		var oldestAt int64
		n := 0
		for k, v := range d.states {
			if n == 0 || v.seen < oldestAt {
				oldest, oldestAt = k, v.seen
			}
			n++
			if n == 32 {
				break
			}
		}
		delete(d.states, oldest)
	}
	key.Model, key.Group = strings.Clone(key.Model), strings.Clone(key.Group)
	state := &poolNotice{kind: a.Kind, healthy: a.Healthy, sequence: a.Sequence, seen: now, chat: cfg.MonitorTelegramChatID}
	d.states[key] = state
	if !enabled {
		state.silent = true // silent baseline, never notify on initial health
		return
	}
	if same {
		state.last, state.sent = prev.last, prev.sent
	}
	state.pending = true
	item := channelAlert{kind: a.Kind, id: a.ID, text: poolAlertText(a), token: cfg.MonitorTelegramBotToken, chatID: cfg.MonitorTelegramChatID,
		receipt: &poolReceipt{owner: d, key: key, state: state}}
	if !queue.enqueue(item) {
		item.receipt.finishLocked(item, queue, false, true)
	}
}

func queuePoolAlert(a perfmetrics.PoolAlert, scope string) {
	cfg := ps.GetPerformanceSettingSnapshot()
	startChannelAlerts.Do(func() { go channelAlerts.run() })
	poolNotices.enqueue(a, scope, cfg, time.Now().Unix(), &channelAlerts)
}

func poolAlertText(a perfmetrics.PoolAlert) string {
	clean := func(s string) string { return fmt.Sprintf("%.64s", strings.Join(strings.Fields(s), " ")) }
	mode := i18n.Translate("", i18n.MsgPoolNonStream)
	if a.Stream {
		mode = i18n.Translate("", i18n.MsgPoolStream)
	}
	route := fmt.Sprintf("%s · %s · %s · %s", clean(a.Group), clean(a.Model), a.Protocol, mode)
	if a.ID > 0 {
		route = fmt.Sprintf("#%d · %s", a.ID, route)
	}
	data := map[string]any{"Count": a.Count, "Limit": a.Threshold, "MS": a.P95, "Stream": a.Stream, "Provider": clean(a.Provider)}
	var msg string
	if a.Healthy {
		switch a.Kind {
		case ps.PoolEmpty:
			msg = i18n.MsgPoolAvailable
		case ps.PoolSingle:
			msg = i18n.MsgPoolRedundant
		case ps.PoolSuccess:
			msg = i18n.MsgPoolSuccessRecovered
			data["Rate"] = fmt.Sprintf("%.2f", 100*float64(a.Successes)/float64(a.Count))
		case ps.PoolLatency:
			msg = i18n.MsgPoolLatencyRecovered
		case ps.PoolLowMargin, ps.PoolLoss:
			msg = i18n.MsgPoolMarginRecovered
			data["Count"] = a.Matched
			data["Rate"] = fmt.Sprintf("%.2f", 100**a.Margin)
		}
		return "Token AI Gate · " + i18n.Translate("", msg, data) + "\n" + route
	}
	switch a.Kind {
	case ps.PoolOpened:
		msg = i18n.MsgPoolOpened
	case ps.PoolRecovered:
		msg = i18n.MsgPoolRecovered
	case ps.PoolEmpty:
		msg = i18n.MsgPoolEmpty
	case ps.PoolSingle:
		msg = i18n.MsgPoolSingle
	case ps.PoolSuccess:
		msg = i18n.MsgPoolSuccess
		data["Rate"] = fmt.Sprintf("%.2f", 100*float64(a.Successes)/float64(a.Count))
	case ps.PoolLatency:
		msg = i18n.MsgPoolLatency
	case ps.PoolLowMargin, ps.PoolLoss:
		return i18n.Translate("", i18n.MsgChannelMarginAlert, map[string]any{
			"Loss": a.Kind == ps.PoolLoss, "ID": a.ID, "Group": clean(a.Group), "Model": clean(a.Model),
			"Count": a.Matched, "Revenue": fmt.Sprintf("%.6f", a.MatchedUSD), "Cost": fmt.Sprintf("%.6f", a.CostUSD),
		}) + "\n" + string(a.Protocol) + " · " + mode
	}
	return "Token AI Gate · " + i18n.Translate("", msg, data) + "\n" + route
}
