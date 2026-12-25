package performance_setting

import (
	"strconv"
	"strings"
)

type PoolAlertKind string

const (
	PoolOpened    PoolAlertKind = "opened"
	PoolRecovered PoolAlertKind = "recovered"
	PoolEmpty     PoolAlertKind = "empty"
	PoolSingle    PoolAlertKind = "single"
	PoolSuccess   PoolAlertKind = "success"
	PoolLatency   PoolAlertKind = "latency"
	PoolLowMargin PoolAlertKind = "low_margin"
	PoolLoss      PoolAlertKind = "loss"
)

type PoolAlertSettings struct {
	Configured bool   `json:"configured"`
	Opened     bool   `json:"opened"`
	Recovered  bool   `json:"recovered"`
	Empty      bool   `json:"empty"`
	Single     bool   `json:"single"`
	Success    bool   `json:"success"`
	Latency    bool   `json:"latency"`
	LowMargin  bool   `json:"low_margin"`
	Loss       bool   `json:"loss"`
	SuccessPct int    `json:"success_pct"`
	FirstMS    int    `json:"first_ms"`
	TotalMS    int    `json:"total_ms"`
	MarginPct  int    `json:"margin_pct"`
	MinSamples int    `json:"min_samples"`
	Cooldown   int    `json:"cooldown"`
	Sources    string `json:"sources"`
	// Compiled only on the copy published to readers. Never mutate after publish.
	providers map[int]string
}

func DefaultPoolAlerts() PoolAlertSettings {
	return PoolAlertSettings{SuccessPct: 95, FirstMS: 5000, TotalMS: 30000, MarginPct: 10, MinSamples: 20, Cooldown: 15}
}

func (a PoolAlertSettings) Enabled(kind PoolAlertKind) bool {
	switch kind {
	case PoolOpened:
		return a.Opened
	case PoolRecovered:
		return a.Recovered
	case PoolEmpty:
		return a.Empty
	case PoolSingle:
		return a.Single
	case PoolSuccess:
		return a.Success
	case PoolLatency:
		return a.Latency
	case PoolLowMargin:
		return a.LowMargin
	case PoolLoss:
		return a.Loss
	}
	return false
}

func (a PoolAlertSettings) Any() bool {
	return a.Opened || a.Recovered || a.Empty || a.Single || a.Success || a.Latency || a.LowMargin || a.Loss
}

func (a PoolAlertSettings) Provider(id int) string { return a.providers[id] }

// Prepare validates all inputs together. Never guess upstream identity from a
// domain, directory, tag or key. A channel may have only one explicit owner.
func (a *PoolAlertSettings) Prepare() bool {
	if a.SuccessPct < 1 || a.SuccessPct > 100 || a.MarginPct < 1 || a.MarginPct > 100 ||
		a.FirstMS < 1 || a.FirstMS > 600000 || a.TotalMS < 1 || a.TotalMS > 600000 ||
		a.MinSamples < 5 || a.MinSamples > 64 || a.Cooldown < 1 || a.Cooldown > 1440 || len(a.Sources) > 32768 {
		return false
	}
	providers := make(map[int]string)
	for line := range strings.SplitSeq(a.Sources, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, ids, ok := strings.Cut(line, "=")
		name = strings.ToLower(strings.TrimSpace(name))
		if !ok || name == "" || len(name) > 64 || strings.ContainsAny(name, ",\t\r") {
			return false
		}
		for raw := range strings.SplitSeq(ids, ",") {
			id, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || id <= 0 || providers[id] != "" {
				return false
			}
			providers[id] = name
		}
	}
	a.providers = providers
	return true
}
