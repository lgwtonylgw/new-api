package perfmetrics

import (
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	ps "github.com/QuantumNous/new-api/setting/performance_setting"
)

// Only exact, operator-approved groups participate. No wildcard or implicit rollout.
func PoolActive(group string) bool {
	if group == "" || !perf_metrics_setting.GetSetting().Enabled {
		return false
	}
	for allowed := range strings.SplitSeq(os.Getenv("MODEL_POOL_GROUPS"), ",") {
		if strings.TrimSpace(allowed) == group {
			return true
		}
	}
	return false
}

type Financials struct {
	Settled    int      `json:"settled"`
	Matched    int      `json:"matched"`
	ChargedUSD float64  `json:"charged_usd"`
	MatchedUSD float64  `json:"matched_usd"`
	CostUSD    float64  `json:"cost_usd"`
	ProfitUSD  *float64 `json:"profit_usd"`
	Margin     *float64 `json:"margin"`
}

func validUSD(v *float64) bool { return v != nil && *v >= 0 && *v <= 1e12 }
func (f *Financials) add(revenue, cost *float64) {
	if !validUSD(revenue) {
		return
	}
	f.Settled++
	f.ChargedUSD += *revenue
	if !validUSD(cost) {
		return
	}
	f.Matched++
	f.MatchedUSD += *revenue
	f.CostUSD += *cost
}
func (f *Financials) finish() {
	if f.Matched == 0 {
		return
	}
	profit := f.MatchedUSD - f.CostUSD
	f.ProfitUSD = &profit
	if f.MatchedUSD > 0 {
		margin := profit / f.MatchedUSD
		if !math.IsInf(margin, 0) {
			f.Margin = &margin
		}
	}
}

type PoolAlert struct {
	PoolKey
	Healthy                         bool
	Sequence                        uint64
	Kind                            ps.PoolAlertKind
	ID, Count, Successes, Threshold int
	P95                             int64
	Provider                        string
	Financials
}

type PoolKey struct {
	Group, Model string
	Protocol     types.RelayFormat
	Stream       bool
}
type routeKey struct {
	PoolKey
	id int
}

func routeOf(d AttemptDimensions) routeKey {
	return routeKey{PoolKey{d.Group, d.Model, d.Protocol, d.Stream}, d.ChannelID}
}

const (
	rankWindow     = int64(15 * 60 * 1000)
	maxRoutes      = 4096
	minRankSamples = 20
)

type observation struct {
	end, latency  int64
	failed        bool
	revenue, cost *float64
}

// Each reservation has its own identity, even within the same millisecond.
type RecoveryTrial struct {
	pool    *routePool
	key     routeKey
	expires int64
}

type routeState struct {
	recent          []observation
	pairs           []observation
	mapped          string
	until           int64
	trial           *RecoveryTrial
	backoff, passes int
}
type routePool struct {
	mu       sync.Mutex
	sequence uint64
	routes   map[routeKey]*routeState
}

func newRoutePool() *routePool { return &routePool{routes: make(map[routeKey]*routeState)} }

func (s *routeState) trip(now int64) {
	s.until = now + min(int64(300000), int64(30000)<<s.backoff)
	s.backoff = min(4, s.backoff+1)
	s.trial = nil
	s.passes = 0
}

func (s *routeState) blocked(now int64) bool {
	return s != nil && (now < s.until || s.trial != nil && now < s.trial.expires)
}

// Called with the route pool locked, after checking blocked.
func (p *routePool) reserve(key routeKey, now int64) *RecoveryTrial {
	s := p.routes[key]
	if s == nil || s.until == 0 {
		return nil
	}
	s.trial = &RecoveryTrial{pool: p, key: key, expires: now + 120000}
	return s.trial
}

// Release also covers early rejection, cancelled requests and ignored outcomes.
func (t *RecoveryTrial) Release() {
	if t == nil {
		return
	}
	p := t.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.routes[t.key]; s != nil && s.trial == t {
		s.trial = nil
	}
}

func (s *routeState) record(o observation, trial *RecoveryTrial) {
	now := o.end
	if s.trial != trial || s.until != 0 && (trial == nil || now >= trial.expires) {
		return
	}
	// Include trial results so a repeatedly failing route cannot age out of
	// isolation while it is still returning errors.
	s.appendSample(o)
	if s.until != 0 {
		if o.failed {
			s.trip(now)
			return
		}
		s.trial = nil
		s.passes++
		if s.passes < 3 {
			return
		}
		s.until, s.backoff, s.passes = 0, 0, 0
		s.recent = s.recent[len(s.recent)-3:]
		return
	}
	if !o.failed {
		return
	}
	failures, n, streak := 0, 0, 0
	for _, a := range s.recent {
		if a.end < now-60000 {
			continue
		}
		n++
		if a.failed {
			failures++
			streak++
		} else {
			streak = 0
		}
	}
	if streak >= 3 || n >= 20 && failures*5 >= n {
		s.trip(now)
	}
}

func (s *routeState) appendSample(o observation) {
	if len(s.recent) == 64 {
		s.recent = s.recent[1:]
	}
	s.recent = append(s.recent, o)
}

func (p *routePool) observe(a attemptSample, trial *RecoveryTrial) []PoolAlert {
	key := routeOf(a.AttemptDimensions)
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.routes[key]
	late := trial != nil && (state == nil || state.trial != trial || a.endMs >= trial.expires) ||
		state != nil && state.until != 0 && trial == nil
	if late && (state == nil || state.mapped != a.UpstreamModel) {
		return nil
	}
	if state == nil && len(p.routes) >= maxRoutes {
		for k, v := range p.routes {
			if v.last() < a.endMs-rankWindow && !v.blocked(a.endMs) {
				delete(p.routes, k)
			}
		}
		if len(p.routes) >= maxRoutes {
			return nil
		}
	}
	if state == nil || state.mapped != a.UpstreamModel {
		state = &routeState{mapped: a.UpstreamModel}
		p.routes[key] = state
		trial = nil
	}
	latency := a.elapsedMs
	if a.Stream {
		latency = a.firstOutputMs
	}
	o := observation{a.endMs, latency, a.failed, a.charge, a.cost}
	// A settled pair survives circuit resets. Late responses for the same
	// mapping can contribute cost but cannot alter trial ownership or rank.
	if validUSD(o.revenue) && validUSD(o.cost) {
		if len(state.pairs) == 64 {
			state.pairs = state.pairs[1:]
		}
		state.pairs = append(state.pairs, o)
	}
	alerts := ps.GetPerformanceSettingSnapshot().PoolAlerts
	p.sequence++
	if late {
		return state.marginAlerts(nil, key, o, alerts, p.sequence)
	}
	wasOpen := state.until != 0
	if PoolActive(a.Group) {
		state.record(o, trial)
	} else {
		state.appendSample(o)
	}
	if !alerts.Any() {
		return nil
	}
	out := state.alerts(key, o, wasOpen, alerts)
	for i := range out {
		out[i].Sequence = p.sequence
	}
	return out
}

func (s *routeState) alerts(key routeKey, latest observation, wasOpen bool, cfg ps.PoolAlertSettings) []PoolAlert {
	var out []PoolAlert
	event := PoolAlert{PoolKey: key.PoolKey, ID: key.id}
	switch {
	case (cfg.Opened || cfg.Recovered) && !wasOpen && s.until != 0:
		event.Kind = ps.PoolOpened
		out = append(out, event)
	case (cfg.Opened || cfg.Recovered) && wasOpen && s.until == 0:
		event.Kind = ps.PoolRecovered
		out = append(out, event)
	}
	if (cfg.Success || cfg.Latency) && len(s.recent) >= cfg.MinSamples {
		q := s.quality(key.id, latest.end)
		if cfg.Success && q.n >= cfg.MinSamples {
			event.Healthy = q.successes*100 >= q.n*cfg.SuccessPct
			event.Kind, event.Count, event.Successes, event.Threshold = ps.PoolSuccess, q.n, q.successes, cfg.SuccessPct
			out = append(out, event)
		}
		threshold := cfg.TotalMS
		if key.Stream {
			threshold = cfg.FirstMS
		}
		if cfg.Latency && q.measured >= cfg.MinSamples {
			event.Healthy = q.p95 <= int64(threshold)
			event.Kind, event.Count, event.P95, event.Threshold = ps.PoolLatency, q.measured, q.p95, threshold
			out = append(out, event)
		}
	}
	return s.marginAlerts(out, key, latest, cfg, 0)
}

func (s *routeState) marginAlerts(out []PoolAlert, key routeKey, latest observation, cfg ps.PoolAlertSettings, seq uint64) []PoolAlert {
	if !(cfg.LowMargin || cfg.Loss) || !validUSD(latest.cost) || !validUSD(latest.revenue) {
		return out
	}
	event := PoolAlert{PoolKey: key.PoolKey, ID: key.id, Sequence: seq, Threshold: cfg.MarginPct}
	for _, o := range s.pairs {
		if o.end >= latest.end-rankWindow {
			event.add(o.revenue, o.cost)
		}
	}
	event.finish()
	if event.Matched < 5 {
		return out
	}
	switch {
	case *event.ProfitUSD < 0:
		event.Kind = ps.PoolLoss
	case event.Margin == nil:
		return out
	case *event.Margin*100 < float64(cfg.MarginPct)-1e-9:
		event.Kind = ps.PoolLowMargin
	default:
		event.Kind, event.Healthy = ps.PoolLowMargin, true
	}
	return append(out, event)
}

// Assess all eligible priorities before retries or ranking narrow the list.
// Unknown providers are never assumed to share a source.
func PoolAvailability(key PoolKey, candidates []model.RouteCandidate, cfg ps.PoolAlertSettings) []PoolAlert {
	return channelAttempts.pool.availability(key, candidates, cfg, time.Now().UnixMilli())
}

func (p *routePool) availability(key PoolKey, candidates []model.RouteCandidate, cfg ps.PoolAlertSettings, now int64) []PoolAlert {
	active := PoolActive(key.Group)
	if active {
		p.mu.Lock()
		defer p.mu.Unlock()
	}
	event := PoolAlert{PoolKey: key}
	var unknown, redundant bool
	for _, c := range candidates {
		if active {
			s := p.routes[routeKey{key, c.ID}]
			if s != nil && s.until != 0 && s.last() >= now-rankWindow {
				continue
			}
		}
		owner := cfg.Provider(c.ID)
		switch {
		case owner == "":
			unknown = true
		case event.Provider == "":
			event.Provider = owner
		case owner != event.Provider:
			redundant = true
		}
		event.Count++
		if event.Count == 1 {
			event.ID = c.ID
		} else {
			event.ID = 0
		}
	}
	var out []PoolAlert
	if cfg.Empty {
		out = append(out, PoolAlert{PoolKey: key, Kind: ps.PoolEmpty, Count: event.Count, Healthy: event.Count > 0})
	}
	// Two known providers prove redundancy even when others are unknown.
	if cfg.Single && (redundant || event.Count == 1 || event.Count > 1 && !unknown) {
		event.Kind, event.Healthy = ps.PoolSingle, redundant
		out = append(out, event)
	}
	return out
}
func (s *routeState) last() int64 {
	if s == nil || len(s.recent) == 0 {
		return 0
	}
	return s.recent[len(s.recent)-1].end
}
func (s *routeState) status(now int64) string {
	if s == nil || s.last() < now-rankWindow {
		return "stale"
	}
	if s.until > now {
		return "open"
	}
	if s.until > 0 {
		return "recovering"
	}
	if len(s.recent) < minRankSamples || s.recent[len(s.recent)-minRankSamples].end < now-rankWindow {
		return "learning"
	}
	return "ready"
}
func (p *routePool) state(k routeKey, now int64) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.routes[k].status(now)
}

func (p *routePool) eligible(key routeKey, now int64) bool {
	s := p.routes[key]
	if s.blocked(now) {
		return false
	}
	if s != nil && s.until != 0 && s.last() < now-rankWindow {
		delete(p.routes, key)
	}
	return true
}

func (p *routePool) tryAffinity(key routeKey, now int64) (bool, *RecoveryTrial) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.eligible(key, now) {
		return false, nil
	}
	return true, p.reserve(key, now)
}

func TryAffinity(k PoolKey, id int) (bool, *RecoveryTrial) {
	return channelAttempts.pool.tryAffinity(routeKey{k, id}, time.Now().UnixMilli())
}

type quality struct {
	id                     int
	n, successes, measured int
	success                float64
	p95                    int64
	costFraction           float64
}

func (s *routeState) quality(id int, now int64) quality {
	n, success := 0, 0
	var amounts Financials
	var times [64]int64
	measurements := times[:0]
	for _, o := range s.recent {
		if o.end < now-rankWindow {
			continue
		}
		n++
		if !o.failed {
			success++
			amounts.add(o.revenue, o.cost)
			if o.latency >= 0 {
				measurements = append(measurements, o.latency)
			}
		}
	}
	q := quality{id: id, p95: -1, costFraction: -1, n: n, successes: success, measured: len(measurements)}
	// Compare cost per dollar of the same group's traffic only when
	// every successful attempt has an attributable provider cost.
	if amounts.Matched == success && success >= minRankSamples && amounts.MatchedUSD > 0 {
		q.costFraction = amounts.CostUSD / amounts.MatchedUSD
	}
	if n >= minRankSamples {
		q.success = float64(success) / float64(n)
	}
	if len(measurements) > 0 {
		slices.Sort(measurements)
		q.p95 = measurements[(95*len(measurements)-1)/100]
	}
	return q
}

func (p *routePool) choose(k PoolKey, candidates []model.RouteCandidate, used []int, now int64, explore bool) (map[int]bool, string, *RecoveryTrial) {
	p.mu.Lock()
	defer p.mu.Unlock()
	priority := int64(math.MinInt64)
	var tier []int
	for _, c := range candidates {
		if slices.Contains(used, c.ID) {
			continue
		}
		if !p.eligible(routeKey{k, c.ID}, now) {
			continue
		}
		if c.Priority > priority {
			priority = c.Priority
			tier = nil
		}
		if c.Priority == priority {
			tier = append(tier, c.ID)
		}
	}
	keep := make(map[int]bool)
	if len(tier) == 0 {
		return keep, "unavailable", nil
	}
	best := 0.0
	var scores []quality
	var learning []int
	for _, id := range tier {
		key := routeKey{k, id}
		state := p.routes[key]
		if state != nil && state.until != 0 {
			return map[int]bool{id: true}, "recovery", p.reserve(key, now)
		}
		if state.status(now) == "ready" {
			keep[id] = true
			q := state.quality(id, now)
			best = max(best, q.success)
			scores = append(scores, q)
		} else {
			learning = append(learning, id)
		}
	}
	if len(scores) == 0 || explore && len(used) == 0 && len(learning) > 0 {
		clear(keep)
		for _, id := range learning {
			keep[id] = true
		}
		if len(scores) == 0 {
			return keep, "priority", nil
		}
		return keep, "learning", nil
	}
	fastest := int64(math.MaxInt64)
	comparable := true
	for _, q := range scores {
		if q.success+0.01 < best {
			delete(keep, q.id)
			continue
		}
		comparable = comparable && q.measured >= 10
		fastest = min(fastest, q.p95)
	}
	if len(keep) == 1 || !comparable {
		return keep, "reliability", nil
	}
	for _, q := range scores {
		if q.p95 > fastest+max(int64(50), fastest/10) {
			delete(keep, q.id)
		}
	}
	if len(keep) < 2 {
		return keep, "latency", nil
	}
	cheapest := math.MaxFloat64
	for _, q := range scores {
		if keep[q.id] {
			if q.costFraction < 0 || math.IsInf(q.costFraction, 0) {
				return keep, "latency", nil
			}
			cheapest = min(cheapest, q.costFraction)
		}
	}
	for _, q := range scores {
		if keep[q.id] && q.costFraction > cheapest+0.05 {
			delete(keep, q.id)
		}
	}
	return keep, "cost", nil
}

func RankChannels(k PoolKey, used []int, candidates []model.RouteCandidate) (map[int]bool, string, *RecoveryTrial) {
	// All learning routes together share 5% of eligible initial choices.
	return channelAttempts.pool.choose(k, candidates, used, time.Now().UnixMilli(), rand.IntN(20) == 0)
}
