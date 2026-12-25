package service

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	ps "github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// Only notification code consumes this cache. A live selection always uses
// current channel permissions, filters, priorities and circuit reservations.
type inventoryKey struct {
	perfmetrics.PoolKey
	scope string
}

type poolInventory struct {
	seen, checked time.Time
	candidates    []model.RouteCandidate
	configured    bool
	loading       bool
}

type inventoryCache struct {
	mu    sync.Mutex
	views map[inventoryKey]*poolInventory
}

var watchedPools = inventoryCache{views: make(map[inventoryKey]*poolInventory)}

const inventoryTTL = 15 * time.Second
const inventoryRetention = 15 * time.Minute

func inventoryFor(c *gin.Context, k perfmetrics.PoolKey, affinity bool) (inventoryKey, *poolInventory) {
	filters, err := common.Marshal(GetChannelConstraints(c).Filters)
	if err != nil || len(filters) > 4096 || len(k.Model) > 512 || len(k.Group) > 512 {
		c.Set(poolInventoryKey, inventoryKey{})
		return inventoryKey{}, nil
	}
	k.Model, k.Group = strings.Clone(k.Model), strings.Clone(k.Group)
	key := inventoryKey{k, string(filters)}
	c.Set(poolInventoryKey, key)
	return key, watchedPools.begin(key, affinity, time.Now())
}

func (w *inventoryCache) begin(key inventoryKey, affinity bool, now time.Time) *poolInventory {
	w.mu.Lock()
	defer w.mu.Unlock()
	v := w.views[key]
	if v == nil {
		if len(w.views) >= 4096 {
			var oldest inventoryKey
			var seen time.Time
			n := 0
			for k, entry := range w.views {
				if n == 0 || entry.seen.Before(seen) {
					oldest, seen = k, entry.seen
				}
				n++
				if n == 32 {
					break
				}
			}
			delete(w.views, oldest)
		}
		v = &poolInventory{}
		w.views[key] = v
	}
	v.seen = now
	if affinity {
		if now.Sub(v.checked) < inventoryTTL {
			v.notify(key)
			return nil
		}
		if v.loading {
			return nil
		}
		v.loading = true
	}
	return v
}

func (w *inventoryCache) notify(key inventoryKey) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if v := w.views[key]; v != nil {
		v.notify(key)
	}
}

func (v *poolInventory) notify(key inventoryKey) {
	if !v.configured || !perf_metrics_setting.GetSetting().Enabled {
		return
	}
	cfg := ps.GetPerformanceSettingSnapshot().PoolAlerts
	events := perfmetrics.PoolAvailability(key.PoolKey, v.candidates, cfg)
	if cfg.Single && !slices.ContainsFunc(events, func(a perfmetrics.PoolAlert) bool { return a.Kind == ps.PoolSingle }) {
		poolNotices.interruptSingle(key.PoolKey, key.scope)
	}
	for _, event := range events {
		queuePoolAlert(event, key.scope)
	}
}

// Run database lookups outside the lock. A transition replaces the view,
// invalidating even a lookup that started just before the status change.
func (w *inventoryCache) publish(key inventoryKey, v *poolInventory, candidates []model.RouteCandidate, err error) {
	if v == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.views[key] != v {
		return
	}
	configured := len(candidates) > 0
	if !configured && err == nil {
		if len(v.candidates) == 0 && time.Since(v.checked) < inventoryTTL {
			v.loading = false
			v.notify(key)
			return
		}
		w.mu.Unlock()
		configured, err = model.IsModelConfiguredForGroups([]string{key.Group}, key.Model)
		w.mu.Lock()
		if w.views[key] != v {
			return
		}
	}
	v.loading = false
	if err != nil {
		return
	}
	v.checked, v.candidates, v.configured = time.Now(), candidates, configured
	v.notify(key)
}

func (w *inventoryCache) refresh(key inventoryKey, v *poolInventory) {
	var candidates []model.RouteCandidate
	var filters []dto.ChannelFilter
	err := common.UnmarshalJsonStr(key.scope, &filters)
	if err == nil {
		_, err = model.SelectSatisfiedChannel(key.Group, key.Model, 0, filters, func(in []model.RouteCandidate) map[int]bool {
			candidates = in
			return map[int]bool{}
		})
	}
	w.publish(key, v, candidates, err)
}

// Called after both the channel transaction and its routing cache update.
// Re-read the filtered candidates, including previously empty groups.
func (w *inventoryCache) channelChanged(id int) {
	cfg := ps.GetPerformanceSettingSnapshot().PoolAlerts
	if !(cfg.Empty || cfg.Single) || !perf_metrics_setting.GetSetting().Enabled {
		return
	}
	var groups, models []string
	if ch, err := model.CacheGetChannel(id); err == nil && ch != nil {
		groups, models = ch.GetGroups(), ch.GetModels()
	}
	refresh := make(map[inventoryKey]*poolInventory)
	w.mu.Lock()
	for key, v := range w.views {
		if time.Since(v.seen) > inventoryRetention {
			delete(w.views, key)
			continue
		}
		if !slices.ContainsFunc(v.candidates, func(c model.RouteCandidate) bool { return c.ID == id }) &&
			!(slices.Contains(groups, key.Group) && (slices.Contains(models, key.Model) || slices.Contains(models, ratio_setting.RoutingMatchModelName(key.Model)))) {
			continue
		}
		next := &poolInventory{seen: v.seen, loading: true}
		w.views[key], refresh[key] = next, next
	}
	w.mu.Unlock()
	for key, v := range refresh {
		w.refresh(key, v)
	}
}
