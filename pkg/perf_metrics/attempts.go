package perfmetrics

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
)

// Keep recent attempts separate from the existing final-request performance
// series. No database, network, or background work runs on the relay path.
var channelAttempts = newAttemptStore(32768)

type AttemptDimensions struct {
	ChannelID     int               `json:"channel_id"`
	Model         string            `json:"model"`
	UpstreamModel string            `json:"upstream_model"`
	Group         string            `json:"group"`
	Protocol      types.RelayFormat `json:"protocol"`
	Stream        bool              `json:"stream"`
}

type ChannelHealthRow struct {
	AttemptDimensions
	ChannelName      string `json:"channel_name"`
	Attempts         int    `json:"attempts"`
	Failures         int    `json:"failures"`
	Recovered        int    `json:"recovered"`
	AverageMs        int64  `json:"average_ms"` // All attempts, kept for existing consumers.
	SuccessAverageMs *int64 `json:"success_average_ms"`
	FailureAverageMs *int64 `json:"failure_average_ms"`
	FirstDataP95Ms   *int64 `json:"first_data_p95_ms"`
	FirstDataCount   int    `json:"first_data_count"`
	LastSeen         int64  `json:"last_seen"`
	LastStatus       int    `json:"last_status"`
	LastFailed       bool   `json:"last_failed"`
	FirstOutputCount int    `json:"first_output_count"`
	FirstOutputP95Ms *int64 `json:"first_output_p95_ms"`
	Circuit          string `json:"circuit"`
	Active           bool   `json:"routing_active"`
	Financials
}

type ChannelHealthSnapshot struct {
	Enabled   bool               `json:"enabled"`
	Truncated bool               `json:"truncated"`
	AsOf      int64              `json:"as_of"`
	Rows      []ChannelHealthRow `json:"rows"`
}

type attemptSample struct {
	AttemptDimensions
	channelName                   string
	endMs, elapsedMs, firstDataMs int64
	status                        int
	failed                        bool
	recovered                     bool
	firstOutputMs                 int64
	charge, cost                  *float64
}

type attemptStore struct {
	mu            sync.Mutex
	samples       []attemptSample
	next          int
	overwrittenMs int64
	pool          *routePool
}

func newAttemptStore(capacity int) *attemptStore {
	return &attemptStore{samples: make([]attemptSample, 0, capacity), pool: newRoutePool()}
}

func RecordChannelAttempt(ctx context.Context, info *relaycommon.RelayInfo, name string, apiErr *types.NewAPIError, trial *RecoveryTrial) []PoolAlert {
	return channelAttempts.finish(ctx, info, name, apiErr, time.Now(), trial)
}

func (s *attemptStore) finish(ctx context.Context, info *relaycommon.RelayInfo, name string, apiErr *types.NewAPIError, end time.Time, trial *RecoveryTrial) (notice []PoolAlert) {
	defer trial.Release()
	timing := info.AttemptTiming
	info.AttemptTiming = relaycommon.AttemptTiming{}
	if timing.Started.IsZero() || end.Before(timing.Started) || info.IsChannelTest || info.GetChannelID() <= 0 ||
		info.OriginModelName == "" || !perf_metrics_setting.GetSetting().Enabled {
		return
	}
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if info.RelayMode != relayconstant.RelayModeChatCompletions && info.RelayMode != relayconstant.RelayModeCompletions {
			return
		}
	case types.RelayFormatGemini:
		if strings.Contains(info.RequestURLPath, "embed") || info.IsGeminiBatchEmbedding {
			return
		}
	case types.RelayFormatClaude, types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction:
	default:
		return
	}
	outcome := ClassifyRelayOutcome(ctx, info, apiErr)
	if outcome == OutcomeIgnored {
		return
	}

	// Clone bounded labels so an input model substring cannot retain the entire
	// request buffer. Never retain the request, credentials, or error text.
	upstream := timing.UpstreamModel
	if upstream == "" {
		upstream = info.GetUpstreamModelName()
	}
	if len(info.OriginModelName) > 512 || len(upstream) > 512 || len(name) > 512 || len(info.UsingGroup) > 512 {
		return
	}
	sample := attemptSample{
		AttemptDimensions: AttemptDimensions{
			ChannelID:     info.GetChannelID(),
			Model:         strings.Clone(info.OriginModelName),
			UpstreamModel: strings.Clone(upstream),
			Group:         strings.Clone(info.UsingGroup),
			Protocol:      info.RelayFormat,
			Stream:        info.IsStream,
		},
		channelName:   strings.Clone(name),
		endMs:         end.UnixMilli(),
		elapsedMs:     end.Sub(timing.Started).Milliseconds(),
		firstDataMs:   -1,
		firstOutputMs: -1,
		charge:        timing.SettledUSD, cost: info.UpstreamCostUSD,
		status:    timing.Status,
		failed:    outcome == OutcomeFailure,
		recovered: info.HadUpstreamFailure && outcome == OutcomeSuccess,
	}
	info.HadUpstreamFailure = sample.failed
	if info.IsStream && !timing.FirstOutput.Before(timing.Started) && !timing.FirstOutput.After(end) {
		sample.firstOutputMs = timing.FirstOutput.Sub(timing.Started).Milliseconds()
	}
	if info.IsStream && !timing.FirstData.Before(timing.Started) && !timing.FirstData.After(end) {
		sample.firstDataMs = timing.FirstData.Sub(timing.Started).Milliseconds()
	}
	notice = s.pool.observe(sample, trial)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.samples) < cap(s.samples) {
		s.samples = append(s.samples, sample)
		return
	}
	s.overwrittenMs = max(s.overwrittenMs, s.samples[s.next].endMs)
	s.samples[s.next] = sample
	s.next = (s.next + 1) % len(s.samples)
	return notice
}

func ChannelHealth(window time.Duration) ChannelHealthSnapshot {
	return channelAttempts.snapshot(time.Now(), window)
}

func (s *attemptStore) snapshot(now time.Time, window time.Duration) ChannelHealthSnapshot {
	out := ChannelHealthSnapshot{Enabled: perf_metrics_setting.GetSetting().Enabled, AsOf: now.Unix(), Rows: []ChannelHealthRow{}}
	if !out.Enabled {
		return out
	}
	start := now.Add(-window).UnixMilli()
	s.mu.Lock()
	samples := slices.Clone(s.samples)
	out.Truncated = s.overwrittenMs != 0 && s.overwrittenMs >= start
	s.mu.Unlock()

	type aggregate struct {
		ChannelHealthRow
		lastMs            int64
		first, output     []int64
		totalMs, failedMs int64
	}
	rows := make(map[AttemptDimensions]*aggregate)
	for _, a := range samples {
		if a.endMs < start || a.endMs > now.UnixMilli() {
			continue
		}
		row := rows[a.AttemptDimensions]
		if row == nil {
			row = &aggregate{}
			row.AttemptDimensions = a.AttemptDimensions
			rows[a.AttemptDimensions] = row
		}
		row.Attempts++
		row.Financials.add(a.charge, a.cost)
		if !a.failed && a.firstOutputMs >= 0 {
			row.output = append(row.output, a.firstOutputMs)
		}
		if a.failed {
			row.Failures++
			row.failedMs += a.elapsedMs
		}
		if a.recovered {
			row.Recovered++
		}
		row.totalMs += a.elapsedMs
		if !a.failed && a.firstDataMs >= 0 {
			row.first = append(row.first, a.firstDataMs)
		}
		if a.endMs >= row.lastMs {
			row.lastMs = a.endMs
			row.ChannelName = a.channelName
			row.LastSeen = a.endMs / 1000
			row.LastStatus = a.status
			row.LastFailed = a.failed
		}
	}
	for _, row := range rows {
		row.Circuit = s.pool.state(routeOf(row.AttemptDimensions), now.UnixMilli())
		row.Active = PoolActive(row.Group)
		row.Financials.finish()
		if n := len(row.output); n > 0 {
			slices.Sort(row.output)
			row.FirstOutputCount = n
			p95 := row.output[(95*n-1)/100]
			row.FirstOutputP95Ms = &p95
		}
		row.AverageMs = row.totalMs / int64(row.Attempts)
		if successes := row.Attempts - row.Failures; successes > 0 {
			avg := (row.totalMs - row.failedMs) / int64(successes)
			row.SuccessAverageMs = &avg
		}
		if row.Failures > 0 {
			avg := row.failedMs / int64(row.Failures)
			row.FailureAverageMs = &avg
		}
		if n := len(row.first); n > 0 {
			slices.Sort(row.first)
			row.FirstDataCount = n
			p95 := row.first[(95*n-1)/100]
			row.FirstDataP95Ms = &p95
		}
		out.Rows = append(out.Rows, row.ChannelHealthRow)
	}
	slices.SortFunc(out.Rows, func(a, b ChannelHealthRow) int {
		if a.Stream != b.Stream {
			if a.Stream {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.ChannelID, b.ChannelID), cmp.Compare(a.Model, b.Model),
			cmp.Compare(a.Group, b.Group), cmp.Compare(a.UpstreamModel, b.UpstreamModel),
			cmp.Compare(a.Protocol, b.Protocol))
	})
	return out
}
