package perfmetrics

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	ps "github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPoolPrefersReliabilityThenLatencyAndRespectsRetry(t *testing.T) {
	p := newRoutePool()
	k := PoolKey{Group: "ops", Model: "chat", Protocol: types.RelayFormatClaude, Stream: true}
	candidates := []model.RouteCandidate{{ID: 1, Priority: 10}, {ID: 2, Priority: 10}, {ID: 3, Priority: 1}}
	now := int64(1800000000000)
	for _, id := range []int{1, 2} {
		s := &routeState{}
		p.routes[routeKey{k, id}] = s
		for i := range 20 {
			s.record(observation{end: now - 20000 + int64(i), latency: int64(id * 1000), failed: id == 1 && i == 1}, nil)
		}
	}
	keep, reason, _ := p.choose(k, candidates, nil, now, false)
	assert.Equal(t, map[int]bool{2: true}, keep)
	assert.Equal(t, "reliability", reason)
	mixed := append(candidates, model.RouteCandidate{ID: 4, Priority: 10})
	keep, _, _ = p.choose(k, mixed, nil, now, false)
	assert.Equal(t, map[int]bool{2: true}, keep)
	keep, reason, _ = p.choose(k, mixed, nil, now, true)
	assert.Equal(t, "learning", reason)
	assert.Equal(t, map[int]bool{4: true}, keep)
	keep, _, _ = p.choose(k, mixed, []int{1}, now, true)
	assert.Equal(t, map[int]bool{2: true}, keep)
	p.routes[routeKey{k, 1}].recent[1].failed = false
	keep, reason, _ = p.choose(k, candidates, nil, now, false)
	assert.Equal(t, "latency", reason)
	assert.Equal(t, map[int]bool{1: true}, keep)
	keep, _, _ = p.choose(k, candidates, []int{1, 2}, now, false)
	assert.Equal(t, map[int]bool{3: true}, keep)
	keep, _, _ = p.choose(k, candidates, nil, now+rankWindow, false)
	assert.Equal(t, map[int]bool{1: true, 2: true}, keep)
}

func TestPoolUsesMatchedCostOnlyToBreakLatencyTie(t *testing.T) {
	p := newRoutePool()
	k := PoolKey{Group: "ops", Model: "m"}
	now := int64(1800000000000)
	candidates := []model.RouteCandidate{{ID: 1}, {ID: 2}}
	for _, id := range []int{1, 2} {
		s := &routeState{}
		p.routes[routeKey{k, id}] = s
		for range 20 {
			s.record(observation{end: now, latency: 1000, revenue: common.GetPointer(1.0), cost: common.GetPointer(0.25 * float64(id))}, nil)
		}
	}
	keep, why, _ := p.choose(k, candidates, nil, now, false)
	assert.Equal(t, "cost", why)
	assert.Equal(t, map[int]bool{1: true}, keep)
	p.routes[routeKey{k, 2}].recent[0].cost = nil
	keep, _, _ = p.choose(k, candidates, nil, now, false)
	assert.Len(t, keep, 2)
}

func TestPoolIsolatesFailuresAndRequiresSerialRecovery(t *testing.T) {
	t.Setenv("MODEL_POOL_GROUPS", "ops")
	p := newRoutePool()
	d := AttemptDimensions{ChannelID: 1, Group: "ops", Model: "chat", Protocol: types.RelayFormatClaude}
	now := int64(1800000000000)
	for i := range 3 {
		p.observe(attemptSample{AttemptDimensions: d, endMs: now + int64(i), failed: true}, nil)
	}
	k := routeOf(d)
	candidates := []model.RouteCandidate{{ID: 1}, {ID: 2}}
	keep, _, _ := p.choose(k.PoolKey, candidates, nil, now+1000, false)
	assert.Equal(t, map[int]bool{2: true}, keep)
	other := k.PoolKey
	other.Model = "unaffected"
	keep, _, _ = p.choose(other, candidates, nil, now+1000, false)
	assert.Len(t, keep, 2)
	p.observe(attemptSample{AttemptDimensions: d, endMs: now + 3000}, nil)
	assert.Equal(t, "open", p.state(k, now+3000))
	for i := range 3 {
		tick := now + 31000 + int64(1000*i)
		keep, why, probe := p.choose(k.PoolKey, candidates, nil, tick, false)
		require.Equal(t, "recovery", why)
		require.NotNil(t, probe)
		require.Equal(t, map[int]bool{1: true}, keep)
		keep, _, _ = p.choose(k.PoolKey, candidates, nil, tick+10, false)
		assert.Equal(t, map[int]bool{2: true}, keep)
		p.observe(attemptSample{AttemptDimensions: d, endMs: tick + 500}, probe)
	}
	assert.Equal(t, "learning", p.state(k, now+35000))
}

func TestPoolAffinityOwnsItsRecoveryTrial(t *testing.T) {
	t.Setenv("MODEL_POOL_GROUPS", "ops")
	p := newRoutePool()
	d := AttemptDimensions{ChannelID: 1, Group: "ops", Model: "chat"}
	k := routeOf(d)
	now := int64(1800000000000)
	for range 3 {
		p.observe(attemptSample{AttemptDimensions: d, endMs: now, failed: true}, nil)
	}
	ok, _ := p.tryAffinity(k, now+1)
	require.False(t, ok)
	ok, expired := p.tryAffinity(k, now+30000)
	require.True(t, ok)
	require.NotNil(t, expired)
	ok, _ = p.tryAffinity(k, now+30001)
	assert.False(t, ok)
	keep, _, _ := p.choose(k.PoolKey, []model.RouteCandidate{{ID: 1}}, nil, now+30001, false)
	assert.Empty(t, keep)
	now = expired.expires
	ok, current := p.tryAffinity(k, now)
	require.True(t, ok)
	require.NotNil(t, current)
	expired.Release()
	p.observe(attemptSample{AttemptDimensions: d, endMs: now + 1}, nil)
	p.observe(attemptSample{AttemptDimensions: d, endMs: now + 2, failed: true}, expired)
	assert.Same(t, current, p.routes[k].trial)
	assert.Zero(t, p.routes[k].passes)
	current.Release()
	for i := range 3 {
		ok, probe := p.tryAffinity(k, now+10+int64(i))
		require.True(t, ok)
		require.NotNil(t, probe)
		p.observe(attemptSample{AttemptDimensions: d, endMs: now + 11 + int64(i)}, probe)
	}
	assert.Equal(t, "learning", p.state(k, now+20))
}

func TestPoolFailedTrialRefreshesIsolation(t *testing.T) {
	p := newRoutePool()
	k := routeKey{PoolKey{Group: "ops", Model: "chat"}, 1}
	now := int64(1800000000000)
	state := &routeState{}
	p.routes[k] = state
	for range 3 {
		state.record(observation{end: now, failed: true}, nil)
	}
	candidates := []model.RouteCandidate{{ID: 1}}
	trial := now + rankWindow - 1000
	_, reason, probe := p.choose(k.PoolKey, candidates, nil, trial, false)
	require.Equal(t, "recovery", reason)
	state.record(observation{end: trial + 500, failed: true}, probe)
	keep, _, _ := p.choose(k.PoolKey, candidates, nil, now+rankWindow+1000, false)
	assert.Empty(t, keep)
	assert.Equal(t, "open", p.state(k, now+rankWindow+1000))
}

func TestPoolAlertSignals(t *testing.T) {
	t.Setenv("MODEL_POOL_GROUPS", "ops")
	cfg := ps.DefaultPoolAlerts()
	cfg.Opened, cfg.Recovered, cfg.Empty, cfg.Single, cfg.Success, cfg.Latency = true, true, true, true, true, true
	cfg.MinSamples = 5
	cfg.Sources = "SuperGPT=1,2\nLLMHub=3"
	require.True(t, cfg.Prepare())
	key := routeKey{PoolKey{Group: "ops", Model: "m", Stream: true}, 1}
	p := newRoutePool()
	s := &routeState{}
	p.routes[key] = s
	now := int64(1800000000000)
	candidates := []model.RouteCandidate{{ID: 1}, {ID: 2}, {ID: 3}}
	full := p.availability(key.PoolKey, candidates, cfg, now)
	require.Len(t, full, 2)
	require.True(t, full[0].Healthy && full[1].Healthy)
	single := p.availability(key.PoolKey, candidates[:2], cfg, now)[1]
	require.False(t, single.Healthy)
	assert.Equal(t, ps.PoolSingle, single.Kind)
	assert.Equal(t, "supergpt", single.Provider)
	partial := p.availability(key.PoolKey, []model.RouteCandidate{{ID: 1}, {ID: 4}}, cfg, now)
	require.Len(t, partial, 1)
	require.Equal(t, ps.PoolEmpty, partial[0].Kind)
	require.True(t, partial[0].Healthy)
	o := observation{end: now, latency: 6000}
	for range 4 {
		s.record(o, nil)
	}
	assert.Empty(t, s.alerts(key, o, false, cfg))
	s.record(o, nil)
	alerts := s.alerts(key, o, false, cfg)
	require.Len(t, alerts, 2)
	require.True(t, alerts[0].Healthy)
	assert.Equal(t, ps.PoolLatency, alerts[1].Kind)
	require.False(t, alerts[1].Healthy)
	nonStream := key
	nonStream.Stream = false
	assert.True(t, s.alerts(nonStream, o, false, cfg)[1].Healthy)
	o.failed = true
	s.record(o, nil)
	alerts = s.alerts(key, o, false, cfg)
	require.Len(t, alerts, 2)
	assert.Equal(t, ps.PoolSuccess, alerts[0].Kind)
	s.record(o, nil)
	s.record(o, nil)
	require.Equal(t, ps.PoolOpened, s.alerts(key, o, false, cfg)[0].Kind)
	empty := p.availability(key.PoolKey, candidates[:1], cfg, now)
	require.Len(t, empty, 1)
	require.Equal(t, ps.PoolEmpty, empty[0].Kind)
	require.False(t, empty[0].Healthy)
	o.failed = false
	for i := range 3 {
		o.end = now + 31000 + int64(i)
		_, trial := p.tryAffinity(key, o.end)
		s.record(o, trial)
		alerts = s.alerts(key, o, true, cfg)
		if i < 2 {
			for _, a := range alerts {
				require.NotEqual(t, ps.PoolRecovered, a.Kind)
			}
		}
	}
	require.Len(t, alerts, 1)
	assert.Equal(t, ps.PoolRecovered, alerts[0].Kind)
}

func TestPoolAlertFinancialWindowSurvivesRecovery(t *testing.T) {
	t.Setenv("MODEL_POOL_GROUPS", "ops")
	cfg := ps.DefaultPoolAlerts()
	cfg.Loss, cfg.LowMargin = true, true
	p := newRoutePool()
	a := attemptSample{AttemptDimensions: AttemptDimensions{ChannelID: 42, Group: "ops", Model: "chat"}, endMs: 1800000000000, charge: common.GetPointer(1.0), cost: common.GetPointer(1.2)}
	key := routeOf(a.AttemptDimensions)
	for range 4 {
		p.observe(a, nil)
	}
	s := p.routes[key]
	s.trip(a.endMs)
	p.observe(a, nil)
	require.Len(t, s.recent, 4)
	require.Len(t, s.pairs, 5)
	a.endMs += 31000
	for range 3 {
		_, trial := p.tryAffinity(key, a.endMs)
		require.NotNil(t, trial)
		p.observe(a, trial)
	}
	require.Len(t, s.recent, 3)
	require.Len(t, s.pairs, 8)
	alerts := s.alerts(key, s.recent[2], false, cfg)
	require.Len(t, alerts, 1)
	require.Equal(t, ps.PoolLoss, alerts[0].Kind)
	require.Equal(t, 8, alerts[0].Matched)
	a.cost = common.GetPointer(0.0)
	for range 70 {
		p.observe(a, nil)
	}
	require.Len(t, s.pairs, 64)
	require.True(t, s.alerts(key, s.recent[63], false, cfg)[0].Healthy)
	a.endMs += rankWindow + 1
	p.observe(a, nil)
	require.Empty(t, s.alerts(key, s.recent[63], false, cfg))
}

func TestHealthPairsOnlyReportedCosts(t *testing.T) {
	cfg := ps.DefaultPoolAlerts()
	cfg.Loss = true
	now := time.Unix(1800000000, 0)
	store := newAttemptStore(32)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, OriginModelName: "chat", UsingGroup: "group", IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 11}}
	for i := range 8 {
		info.AttemptTiming = relaycommon.AttemptTiming{Started: now.Add(-time.Second), FirstOutput: now.Add(-700 * time.Millisecond), SettledUSD: common.GetPointer(0.1)}
		if i > 0 {
			info.UpstreamCostUSD = common.GetPointer(0.12)
		}
		store.finish(t.Context(), info, "A", nil, now, nil)
		key := routeKey{PoolKey{Group: "group", Model: "chat", Stream: true, Protocol: types.RelayFormatClaude}, 11}
		s := store.pool.routes[key]
		notice := s.alerts(key, s.recent[len(s.recent)-1], false, cfg)
		if i == 5 {
			require.Len(t, notice, 1)
			assert.Equal(t, ps.PoolLoss, notice[0].Kind)
			assert.InDelta(t, -0.1, *notice[0].ProfitUSD, 1e-8)
		} else if i < 5 {
			assert.Nil(t, notice)
		}
	}
	rows := store.snapshot(now, time.Minute).Rows
	require.Len(t, rows, 1)
	r := rows[0]
	assert.Equal(t, 8, r.Settled)
	assert.Equal(t, 7, r.Matched)
	assert.InDelta(t, 0.7, r.MatchedUSD, 1e-8)
	assert.InDelta(t, -0.2, *r.Margin, 1e-8)
	assert.Equal(t, int64(300), *r.FirstOutputP95Ms)
	var f Financials
	f.add(common.GetPointer(1.0), nil)
	f.finish()
	assert.Nil(t, f.ProfitUSD)
	f.add(common.GetPointer(0.0), common.GetPointer(0.01))
	f.finish()
	assert.Nil(t, f.Margin)
	assert.Equal(t, -0.01, *f.ProfitUSD)
}

func TestClaudeAttemptsKeepRequestMappingAcrossResolvedVersions(t *testing.T) {
	now := time.Now()
	store := newAttemptStore(4)
	info := &relaycommon.RelayInfo{
		OriginModelName: "public", RelayFormat: types.RelayFormatClaude, IsStream: true,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 11, UpstreamModelName: "alias"},
	}
	for _, failed := range []bool{true, false} {
		info.AttemptTiming = relaycommon.AttemptTiming{Started: now.Add(-time.Second), UpstreamModel: "alias"}
		var apiErr *types.NewAPIError
		if failed {
			apiErr = types.InitOpenAIError("server_error", 502)
		} else {
			info.UpstreamModelName = "resolved-version"
		}
		store.finish(context.Background(), info, "A", apiErr, now, nil)
	}
	rows := store.snapshot(now, time.Minute).Rows
	require.Len(t, rows, 1)
	assert.Equal(t, "alias", rows[0].UpstreamModel)
	assert.Equal(t, 2, rows[0].Attempts)
	assert.Equal(t, 1, rows[0].Failures)
}

func TestChannelAttemptsAcrossRetry(t *testing.T) {
	hotBuckets.Clear()
	t.Cleanup(hotBuckets.Clear)
	now := time.Now()
	ctx := context.Background()
	store := newAttemptStore(8)
	info := &relaycommon.RelayInfo{
		OriginModelName: "test-text", UsingGroup: "first", StartTime: now.Add(-10 * time.Second),
		RelayFormat: types.RelayFormatOpenAIResponses, IsStream: true,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 11, UpstreamModelName: "mapped-a"},
	}
	info.AttemptTiming = relaycommon.AttemptTiming{Started: now.Add(-9 * time.Second), Status: 502}
	store.finish(ctx, info, "A", types.InitOpenAIError("server_error", 502), now.Add(-5*time.Second), nil)
	info.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 22, UpstreamModelName: "mapped-b"}
	info.UsingGroup = "second"
	info.AttemptTiming = relaycommon.AttemptTiming{Started: now.Add(-3 * time.Second), FirstData: now.Add(-2 * time.Second), Status: 200}
	store.finish(ctx, info, "B", nil, now, nil)
	store.finish(ctx, info, "B", nil, now, nil) // already consumed
	RecordRelayResult(ctx, info, nil)

	result := store.snapshot(now, 15*time.Minute)
	require.Len(t, result.Rows, 2)
	a, b := result.Rows[0], result.Rows[1]
	assert.Equal(t, 11, a.ChannelID)
	assert.Equal(t, 1, a.Failures)
	assert.Zero(t, a.Recovered)
	assert.Equal(t, 502, a.LastStatus)
	assert.Equal(t, int64(4000), a.AverageMs)
	assert.Nil(t, a.FirstDataP95Ms)
	assert.Equal(t, 22, b.ChannelID)
	assert.Equal(t, "mapped-b", b.UpstreamModel)
	assert.Equal(t, "second", b.Group)
	assert.Equal(t, 1, b.Attempts)
	assert.Zero(t, b.Failures)
	assert.Equal(t, 1, b.Recovered)
	assert.Equal(t, int64(3000), b.AverageMs)
	require.NotNil(t, b.FirstDataP95Ms)
	assert.Equal(t, int64(1000), *b.FirstDataP95Ms)
	var requests, successes int64
	hotBuckets.Range(func(_, v any) bool {
		counts := v.(*atomicBucket).snapshot()
		requests += counts.requestCount
		successes += counts.successCount
		return true
	})
	assert.Equal(t, int64(1), requests)
	assert.Equal(t, int64(1), successes)
}

func TestChannelAttemptsExcludeNonTrafficAndExpire(t *testing.T) {
	now := time.Unix(1800000000, 0)
	store := newAttemptStore(2)
	ctx := context.Background()
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, OriginModelName: "text", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 9}}
	store.finish(ctx, info, "A", types.InitOpenAIError("server_error", 500), now, nil) // no network call
	info.IsChannelTest = true
	info.AttemptTiming.Started = now.Add(-time.Second)
	store.finish(ctx, info, "A", nil, now, nil)
	info.IsChannelTest = false
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	info.AttemptTiming.Started = now.Add(-time.Second)
	store.finish(canceled, info, "A", nil, now, nil)
	info.AttemptTiming.Started = now.Add(-time.Second)
	store.finish(ctx, info, "A", types.InitOpenAIError("invalid_request_error", 400), now, nil)
	assert.Empty(t, store.snapshot(now, time.Hour).Rows)

	info.IsStream = true
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireTerminal()
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	info.AttemptTiming = relaycommon.AttemptTiming{Started: now.Add(-time.Second), Status: 200}
	store.finish(ctx, info, "A", nil, now, nil)
	stream := store.snapshot(now, time.Hour)
	require.Len(t, stream.Rows, 1)
	assert.Equal(t, 1, stream.Rows[0].Failures)
	assert.Equal(t, 200, stream.Rows[0].LastStatus)
	assert.True(t, stream.Rows[0].LastFailed, "HTTP 200 does not imply a complete stream")
	info.StreamStatus = nil
	info.IsStream = false
	for _, offset := range []time.Duration{time.Minute, 16 * time.Minute} {
		info.AttemptTiming.Started = now.Add(offset - time.Second)
		store.finish(ctx, info, "A", nil, now.Add(offset), nil)
	}
	full := store.snapshot(now.Add(16*time.Minute), time.Hour)
	require.Len(t, full.Rows, 1)
	assert.True(t, full.Truncated)
	assert.Equal(t, 2, full.Rows[0].Attempts)
	recent := store.snapshot(now.Add(17*time.Minute), 15*time.Minute)
	require.Len(t, recent.Rows, 1)
	assert.False(t, recent.Truncated)
	assert.Equal(t, 1, recent.Rows[0].Attempts)
	assert.Empty(t, store.snapshot(now.Add(2*time.Hour), time.Hour).Rows)
}

func TestClassifyRelayOutcome(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  *types.NewAPIError
		want Outcome
	}{
		{"success", context.Background(), nil, OutcomeSuccess},
		{"upstream bad request", context.Background(), types.InitOpenAIError("unknown", 400), OutcomeIgnored},
		{"upstream credentials returned as 400", context.Background(), types.InitOpenAIError("invalid_api_key", 400), OutcomeFailure},
		{"wrapped credentials keep their cause", context.Background(), types.NewErrorWithStatusCode(types.InitOpenAIError("invalid_api_key", 400), types.ErrorCodeInvalidRequest, 400), OutcomeFailure},
		{"upstream context limit returned as 500", context.Background(), types.InitOpenAIError("context_length_exceeded", 500), OutcomeIgnored},
		{"local rate limit", context.Background(), types.NewErrorWithStatusCode(errors.New("limited"), types.ErrorCodeInvalidRequest, 429), OutcomeIgnored},
		{"upstream rate limit", context.Background(), types.InitOpenAIError("rate_limit_exceeded", 429), OutcomeFailure},
		{"local quota", context.Background(), types.NewError(errors.New("quota"), types.ErrorCodeInsufficientUserQuota), OutcomeIgnored},
		{"local violation fee", context.Background(), types.NewError(errors.New("csam"), types.ErrorCodeViolationFeeGrokCSAM), OutcomeIgnored},
		{"local client count token failure", context.Background(), types.NewError(errors.New("bad base64"), types.ErrorCodeCountTokenFailed, types.ErrOptionWithStatusCode(400)), OutcomeIgnored},
		{"local internal count token failure", context.Background(), types.NewError(errors.New("internal"), types.ErrorCodeCountTokenFailed), OutcomeFailure},
		{"upstream quota", context.Background(), types.InitOpenAIError("insufficient_quota", 429), OutcomeFailure},
		{"upstream gateway quota", context.Background(), types.InitOpenAIError(types.ErrorCodeInsufficientUserQuota, 403), OutcomeFailure},
		{"unavailable channel", context.Background(), types.NewErrorWithStatusCode(errors.New("disabled"), types.ErrorCodeGetChannelFailed, 403), OutcomeFailure},
		{"empty upstream response", context.Background(), types.NewError(errors.New("empty"), types.ErrorCodeEmptyResponse), OutcomeFailure},
		{"network failure", context.Background(), types.NewOpenAIError(errors.New("connection refused"), types.ErrorCodeDoRequestFailed, 500), OutcomeFailure},
		{"client cancellation", canceled, types.NewOpenAIError(errors.New("context canceled"), types.ErrorCodeDoRequestFailed, 500), OutcomeIgnored},
		{"upstream deadline", context.Background(), types.NewOpenAIError(context.DeadlineExceeded, types.ErrorCodeDoRequestFailed, 504), OutcomeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ClassifyRelayOutcome(tc.ctx, &relaycommon.RelayInfo{}, tc.err))
		})
	}
	assert.Equal(t, OutcomeIgnored, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{PerformanceBusinessRejection: true}, nil))
}

func TestStreamOutcomeClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(*relaycommon.StreamStatus)
		end  relaycommon.StreamEndReason
		want Outcome
	}{
		{"completed", (*relaycommon.StreamStatus).MarkCompleted, relaycommon.StreamEndReasonEOF, OutcomeSuccess},
		{"business rejection", func(s *relaycommon.StreamStatus) { s.MarkFailed("context_length_exceeded", "", 0) }, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"service error", func(s *relaycommon.StreamStatus) { s.MarkFailed("server_error", "", 0) }, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"error after completion", func(s *relaycommon.StreamStatus) { s.MarkCompleted(); s.MarkFailed("", "server_error", 0) }, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"output limit", func(s *relaycommon.StreamStatus) { s.MarkIncomplete("max_output_tokens") }, relaycommon.StreamEndReasonEOF, OutcomeSuccess},
		{"content filter", func(s *relaycommon.StreamStatus) { s.MarkIncomplete("content_filter") }, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"client cancel", (*relaycommon.StreamStatus).MarkCancelled, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"client gone", nil, relaycommon.StreamEndReasonClientGone, OutcomeIgnored},
		{"timeout", nil, relaycommon.StreamEndReasonTimeout, OutcomeFailure},
		{"missing terminal", nil, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"done marker without terminal", nil, relaycommon.StreamEndReasonDone, OutcomeSuccess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := relaycommon.NewStreamStatus()
			stream.RequireTerminal()
			if tc.mark != nil {
				tc.mark(stream)
			}
			stream.SetEndReason(tc.end, nil)
			assert.Equal(t, tc.want, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{StreamStatus: stream}, nil))
		})
	}
}

func TestClientCancellationDuringUpstreamRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stream := relaycommon.NewStreamStatus()
	stream.RequireTerminal()
	stream.SetEndReason(relaycommon.StreamEndReasonScannerErr, errors.New("reader closed"))
	assert.Equal(t, OutcomeIgnored, ClassifyRelayOutcome(ctx, &relaycommon.RelayInfo{StreamStatus: stream}, nil))

	deadline := relaycommon.NewStreamStatus()
	deadline.SetEndReason(relaycommon.StreamEndReasonClientGone, context.DeadlineExceeded)
	assert.Equal(t, OutcomeFailure, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{StreamStatus: deadline}, nil))
}

func TestPerformanceWindowIncludesCurrentHour(t *testing.T) {
	now := time.Date(2026, 9, 14, 12, 37, 0, 0, time.UTC)
	start, end := queryWindow(now, 24)
	assert.Equal(t, time.Date(2026, 9, 13, 13, 0, 0, 0, time.UTC).Unix(), start)
	assert.Equal(t, now.Unix(), end)
}

func TestHourlySuccessSeriesWeightsSmallerBuckets(t *testing.T) {
	points := recentSuccessSeries(map[int64]counters{
		3600: {requestCount: 100, successCount: 100},
		3900: {requestCount: 1},
		7200: {requestCount: 1, successCount: 1},
	})
	assert.Equal(t, []SuccessRatePoint{{Ts: 3600, SuccessRate: 99.01}, {Ts: 7200, SuccessRate: 100}}, points)
}

func TestRecentHistoryRejectsOversizedModelLists(t *testing.T) {
	_, err := QuerySummaryAll(24, nil, make([]string, 51)...)
	require.EqualError(t, err, "Invalid parameters")
}

// Terminal task sampling: success/failure counts, end-to-end latency, and
// token throughput only for successful tasks that report tokens.
func TestRecordTaskResultSamplesTerminalTasks(t *testing.T) {
	hotBuckets.Clear()
	t.Cleanup(func() { hotBuckets.Clear() })
	now := time.Now().Unix()
	RecordTaskResult(&model.Task{
		Status:     model.TaskStatusSuccess,
		Group:      "a",
		SubmitTime: now - 120,
		StartTime:  now - 100,
		FinishTime: now,
		Properties: model.Properties{OriginModelName: "video-model"},
	}, &relaycommon.TaskInfo{TotalTokens: 5000})
	RecordTaskResult(&model.Task{
		Status:     model.TaskStatusFailure,
		Group:      "a",
		SubmitTime: now - 60,
		FinishTime: now,
		Properties: model.Properties{OriginModelName: "video-model"},
	}, relaycommon.FailTaskInfo("boom"))
	RecordTaskResult(&model.Task{Status: model.TaskStatusSuccess, FinishTime: now}, nil)

	merged := map[bucketKey]counters{}
	hotBuckets.Range(func(key, value any) bool {
		k := key.(bucketKey)
		require.Equal(t, "video-model", k.model)
		require.Equal(t, "a", k.group)
		k.bucketTs = 0
		mergeCounters(merged, k, value.(*atomicBucket).snapshot())
		return true
	})
	assert.Equal(t, counters{
		requestCount:   2,
		successCount:   1,
		totalLatencyMs: 180000,
		outputTokens:   5000,
		generationMs:   100000,
	}, merged[bucketKey{model: "video-model", group: "a"}])
}

// TEST_PERF_MYSQL_DSN / TEST_PERF_POSTGRES_DSN optionally run the aggregation
// against isolated real MySQL/PostgreSQL databases.
func TestPerformanceAggregationAndFlush(t *testing.T) {
	for _, dialect := range []struct{ name, env string }{
		{"sqlite", ""}, {"mysql", "TEST_PERF_MYSQL_DSN"}, {"postgres", "TEST_PERF_POSTGRES_DSN"},
	} {
		t.Run(dialect.name, func(t *testing.T) {
			dsn := ""
			if dialect.env != "" {
				dsn = os.Getenv(dialect.env)
				if dsn == "" {
					t.Skip("isolated test database DSN is not configured")
				}
			}
			t.Setenv("SQL_DSN", dsn)
			oldDB, oldPath, oldMaster, oldRedis := model.DB, common.SQLitePath, common.IsMasterNode, common.RedisEnabled
			oldType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
			common.SQLitePath, common.IsMasterNode, common.RedisEnabled = filepath.Join(t.TempDir(), "perf.db"), false, false
			hotBuckets.Clear()
			t.Cleanup(func() {
				model.DB, common.SQLitePath, common.IsMasterNode, common.RedisEnabled = oldDB, oldPath, oldMaster, oldRedis
				common.SetDatabaseTypes(oldType, oldLogType)
				hotBuckets.Clear()
			})
			require.NoError(t, model.InitDB())
			db := model.DB
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
			require.NoError(t, db.Migrator().DropTable(&model.PerfMetric{}))
			require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))
			versionQuery := "SELECT version()"
			if dialect.name == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("database version: %s", version)

			now := time.Now()
			start, _ := queryWindow(now, 24)
			hour := now.Unix() - now.Unix()%3600 - 3600
			// Historical counters remain usable without reclassification or migration.
			for _, row := range []model.PerfMetric{
				{ModelName: "test-model", Group: "a", BucketTs: hour, RequestCount: 100, SuccessCount: 100, TotalLatencyMs: 100000, TtftCount: 100, TtftSumMs: 10000, OutputTokens: 200, GenerationMs: 40000},
				{ModelName: "test-model", Group: "inactive", BucketTs: hour, RequestCount: 100},
				{ModelName: "test-model", Group: "a", BucketTs: start - 3600, RequestCount: 100},
			} {
				require.NoError(t, model.UpsertPerfMetric(&row))
			}
			groups := []string{"a", "b"}

			RecordRelayResult(context.Background(), &relaycommon.RelayInfo{OriginModelName: "test-model", UsingGroup: "b", StartTime: now}, types.InitOpenAIError("unknown", 400))
			businessRejected, err := QuerySummaryAll(24, groups)
			require.NoError(t, err)
			require.NotNil(t, businessRejected.Summary)
			assert.Equal(t, 100.0, businessRejected.Summary.SuccessRate)

			failure := &atomicBucket{}
			failure.add(Sample{LatencyMs: 2000})
			hotBuckets.Store(bucketKey{model: "test-model", group: "b", bucketTs: hour}, failure)
			before, err := Query(QueryParams{Model: "test-model", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			require.NotNil(t, before.Summary)
			assert.Equal(t, Summary{SuccessRate: 99.01, AvgLatencyMs: 1009, AvgTps: 5}, *before.Summary)
			assert.Equal(t, start, before.WindowStart)
			require.Len(t, before.Series, 1)
			assert.Equal(t, hour, before.Series[0].Ts)
			assert.InDelta(t, 99.01, before.Series[0].SuccessRate, 0.01)
			require.Len(t, before.Groups, 2)

			summary, err := QuerySummaryAll(24, groups)
			require.NoError(t, err)
			assert.Equal(t, before.Summary, summary.Summary)
			require.Len(t, summary.Models, 1)
			assert.Equal(t, 99.01, summary.Models[0].SuccessRate)
			assert.Equal(t, 99.01, summary.Models[0].RecentSuccessSeries[0].SuccessRate)
			encoded, err := common.Marshal(summary)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), "request_count")
			assert.NotContains(t, string(encoded), "success_count")

			flushCompletedBuckets()
			flushCompletedBuckets()
			after, err := Query(QueryParams{Model: "test-model", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Equal(t, before.Summary, after.Summary)
			assert.Equal(t, before.Series, after.Series)

			RecordRelayResult(context.Background(), &relaycommon.RelayInfo{OriginModelName: "test-model", UsingGroup: "a", StartTime: now}, types.InitOpenAIError("context_length_exceeded", 400))
			after, err = Query(QueryParams{Model: "test-model", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Equal(t, before.Summary, after.Summary)
			onlyA, err := Query(QueryParams{Model: "test-model", Group: "a", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Equal(t, 100.0, onlyA.Summary.SuccessRate)
			empty, err := Query(QueryParams{Model: "missing", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Nil(t, empty.Summary)
			assert.Empty(t, empty.Series)

			require.NoError(t, model.UpsertPerfMetric(&model.PerfMetric{ModelName: "second-model", Group: "a", BucketTs: hour, RequestCount: 1}))
			combined, err := QuerySummaryAll(24, groups)
			require.NoError(t, err)
			assert.Equal(t, 98.04, combined.Summary.SuccessRate)
			assert.Equal(t, 99.01, combined.Models[0].SuccessRate)

			t.Run("recent history does not change window summaries", func(t *testing.T) {
				for i := range 26 {
					require.NoError(t, model.UpsertPerfMetric(&model.PerfMetric{
						ModelName: "history-model", Group: "a", BucketTs: hour - int64(i+1)*6*3600,
						RequestCount: 1, SuccessCount: 1,
					}))
				}
				for _, row := range []model.PerfMetric{
					{ModelName: "history-model", Group: "a", BucketTs: hour + 60, RequestCount: 100, SuccessCount: 100},
					{ModelName: "history-model", Group: "inactive", BucketTs: hour + 120, RequestCount: 100},
					{ModelName: "history-model", Group: "a", BucketTs: hour + 2*3600, RequestCount: 1},
					{ModelName: "history-idle", Group: "a", BucketTs: hour - 3*24*3600, RequestCount: 1},
					{ModelName: "history-hidden", Group: "inactive", BucketTs: hour - 3*24*3600, RequestCount: 1},
				} {
					require.NoError(t, model.UpsertPerfMetric(&row))
				}
				require.NoError(t, db.Create(&model.PerfMetric{ModelName: "history-model", Group: "a", BucketTs: hour - 3600}).Error)
				hotFailure := &atomicBucket{}
				hotFailure.add(Sample{})
				hotBuckets.Store(bucketKey{model: "history-model", group: "b", bucketTs: hour + 120}, hotFailure)
				hotSuccess := &atomicBucket{}
				hotSuccess.add(Sample{Success: true})
				hotBuckets.Store(bucketKey{model: "history-hot", group: "a", bucketTs: hour}, hotSuccess)
				hiddenFailure := &atomicBucket{}
				hiddenFailure.add(Sample{})
				hotBuckets.Store(bucketKey{model: "history-hidden", group: "inactive", bucketTs: hour}, hiddenFailure)

				window, err := QuerySummaryAll(24, groups)
				require.NoError(t, err)
				history, err := QuerySummaryAll(24, groups, "history-model", "history-idle", "history-hidden", "history-hot", "missing")
				require.NoError(t, err)
				assert.Equal(t, window.Summary, history.Summary)
				assert.ElementsMatch(t, window.Models, history.Models)
				assert.Equal(t, window.WindowStart, history.WindowStart)
				points := history.RecentSuccessSeries["history-model"]
				require.Len(t, points, 24)
				expected := make([]SuccessRatePoint, 0, 24)
				for i := 23; i > 0; i-- {
					expected = append(expected, SuccessRatePoint{Ts: hour - int64(i)*6*3600, SuccessRate: 100})
				}
				expected = append(expected, SuccessRatePoint{Ts: hour, SuccessRate: 99.01})
				assert.Equal(t, expected, points)
				assert.Equal(t, []SuccessRatePoint{{Ts: hour - 3*24*3600, SuccessRate: 0}}, history.RecentSuccessSeries["history-idle"])
				assert.Equal(t, []SuccessRatePoint{{Ts: hour, SuccessRate: 100}}, history.RecentSuccessSeries["history-hot"])
				assert.Empty(t, history.RecentSuccessSeries["history-hidden"])
				assert.Empty(t, history.RecentSuccessSeries["missing"])

				denied, err := QuerySummaryAll(24, []string{}, "history-model", "history-hidden")
				require.NoError(t, err)
				assert.Empty(t, denied.RecentSuccessSeries)
				flushCompletedBuckets()
				persisted, err := QuerySummaryAll(24, groups, "history-model", "history-hot")
				require.NoError(t, err)
				assert.Equal(t, points, persisted.RecentSuccessSeries["history-model"])
				assert.Equal(t, history.RecentSuccessSeries["history-hot"], persisted.RecentSuccessSeries["history-hot"])
			})

			t.Run("recent history stops at the 7 day boundary even with fewer than 24 samples", func(t *testing.T) {
				historyStart, _ := queryWindow(now, 7*24)
				for _, row := range []model.PerfMetric{
					{ModelName: "history-boundary", Group: "a", BucketTs: historyStart, RequestCount: 1, SuccessCount: 1},
					{ModelName: "history-boundary", Group: "a", BucketTs: historyStart - 3600, RequestCount: 1},
					{ModelName: "history-expired", Group: "a", BucketTs: historyStart - 3600, RequestCount: 1},
				} {
					require.NoError(t, model.UpsertPerfMetric(&row))
				}
				hotExpired := &atomicBucket{}
				hotExpired.add(Sample{Success: true})
				hotBuckets.Store(bucketKey{model: "history-hot-expired", group: "a", bucketTs: historyStart - 3600}, hotExpired)
				hotBoundary := &atomicBucket{}
				hotBoundary.add(Sample{Success: true})
				hotBuckets.Store(bucketKey{model: "history-hot-boundary", group: "a", bucketTs: historyStart}, hotBoundary)

				history, err := QuerySummaryAll(24, groups, "history-boundary", "history-expired", "history-hot-expired", "history-hot-boundary")
				require.NoError(t, err)
				assert.Equal(t, []SuccessRatePoint{{Ts: historyStart, SuccessRate: 100}}, history.RecentSuccessSeries["history-boundary"])
				assert.Equal(t, []SuccessRatePoint{{Ts: historyStart, SuccessRate: 100}}, history.RecentSuccessSeries["history-hot-boundary"])
				assert.Empty(t, history.RecentSuccessSeries["history-expired"])
				assert.Empty(t, history.RecentSuccessSeries["history-hot-expired"])
			})
		})
	}
}

func TestChannelHealthSeparatesEmptyAndSuccessfulStreams(t *testing.T) {
	now := time.Unix(1800000000, 0)
	ctx := context.Background()
	store := newAttemptStore(4)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, OriginModelName: "chat", IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1}}
	for _, reason := range []relaycommon.StreamEndReason{relaycommon.StreamEndReasonDone, relaycommon.StreamEndReasonEOF} {
		info.StreamStatus = relaycommon.NewStreamStatus()
		info.StreamStatus.SetEndReason(reason, nil)
		info.StreamStatus.MarkNoEvent("", 0)
		assert.Equal(t, OutcomeFailure, ClassifyRelayOutcome(ctx, info, nil))
		info.AttemptTiming = relaycommon.AttemptTiming{Started: now.Add(-100 * time.Millisecond), Status: 200}
		store.finish(ctx, info, "A", nil, now, nil)
	}
	failed := store.snapshot(now, time.Hour).Rows
	require.Len(t, failed, 1)
	assert.Nil(t, failed[0].SuccessAverageMs)
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.MarkCompleted()
	info.AttemptTiming = relaycommon.AttemptTiming{Started: now.Add(-10 * time.Second), FirstData: now.Add(-9 * time.Second), Status: 200}
	store.finish(ctx, info, "A", nil, now, nil)
	row := store.snapshot(now, time.Hour).Rows[0]
	assert.Equal(t, 2, row.Failures)
	assert.Equal(t, 1, row.Recovered)
	assert.Equal(t, int64(3400), row.AverageMs)
	require.NotNil(t, row.SuccessAverageMs)
	require.NotNil(t, row.FailureAverageMs)
	assert.Equal(t, int64(10000), *row.SuccessAverageMs)
	assert.Equal(t, int64(100), *row.FailureAverageMs)
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.MarkFailed("server_error", "", 500)
	info.AttemptTiming = relaycommon.AttemptTiming{Started: now.Add(-6 * time.Second), FirstData: now.Add(-time.Second), Status: 200}
	store.finish(ctx, info, "A", nil, now, nil)
	row = store.snapshot(now, time.Hour).Rows[0]
	require.NotNil(t, row.FirstDataP95Ms)
	assert.Equal(t, 1, row.FirstDataCount)
	assert.Equal(t, int64(1000), *row.FirstDataP95Ms)
}
