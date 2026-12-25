package service

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const modelPoolKey = "model_pool_request"
const poolSelectedKey = "model_pool_selected"
const poolTrialKey = "model_pool_trial"

// Set only on stateless HTTP text requests from the distributor. Task, WS,
// provider state and pinned routes retain their original selection semantics.
func SetModelPoolRequest(c *gin.Context, stream, continuation bool) {
	if c.Request.Method != http.MethodPost || continuation || c.ContentType() != gin.MIMEJSON {
		return
	}
	if _, pinned, _ := GetChannelConstraints(c).ResolvedPin(); pinned {
		return
	}
	path := c.Request.URL.Path
	key := perfmetrics.PoolKey{Stream: stream}
	switch path {
	case "/v1/chat/completions", "/v1/completions":
		key.Protocol = types.RelayFormatOpenAI
	case "/v1/messages":
		key.Protocol = types.RelayFormatClaude
	case "/v1/responses":
		key.Protocol = types.RelayFormatOpenAIResponses
	default:
		if !(strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/")) || !(strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")) {
			return
		}
		key.Protocol = types.RelayFormatGemini
		key.Stream = (&dto.GeminiChatRequest{}).IsStream(c.Request)
	}
	c.Set(modelPoolKey, key)
}
func poolFor(c *gin.Context, group, name string) (perfmetrics.PoolKey, bool) {
	v, ok := c.Get(modelPoolKey)
	k, valid := v.(perfmetrics.PoolKey)
	k.Model, k.Group = name, group
	return k, ok && valid && perfmetrics.PoolActive(group)
}

// Auto groups may reset the priority retry index. Keep the safety limit for
// the entire request even if the backup belongs to a different group.
func poolRetryStop(c *gin.Context, remaining int) string {
	if c == nil {
		return ""
	}
	if _, ok := c.Get(modelPoolKey); !ok {
		return ""
	}
	policy := RequestPolicy(c)
	if !c.GetBool(poolSelectedKey) {
		if !perfmetrics.PoolActive(policy.SelectedGroup) {
			return ""
		}
		c.Set(poolSelectedKey, true)
	}
	switch {
	case c.Request.Context().Err() != nil:
		return "client_cancelled"
	case c.Writer.Written():
		return "response_started"
	case remaining <= 0 || policy.Attempts >= 2:
		return "attempt_budget_exhausted"
	}
	return ""
}

func ModelPoolTrial(c *gin.Context) *perfmetrics.RecoveryTrial {
	value, _ := c.Get(poolTrialKey)
	trial, _ := value.(*perfmetrics.RecoveryTrial)
	return trial
}

func affinityRouteAvailable(c *gin.Context, group, name string, id int) bool {
	k, active := poolFor(c, group, name)
	if watchPool(c) {
		if key, v := inventoryFor(c, k, true); v != nil {
			watchedPools.refresh(key, v)
		}
	}
	if !active {
		return true
	}
	ok, trial := perfmetrics.TryAffinity(k, id)
	if ok {
		c.Set(poolSelectedKey, true)
		c.Set(poolTrialKey, trial)
	}
	return ok
}

func pickChannel(c *gin.Context, group, name string, retry int) (*model.Channel, error) {
	filters := GetChannelConstraints(c).Filters
	key, active := poolFor(c, group, name)
	watch := watchPool(c)
	if !watch && !active && !c.GetBool(poolSelectedKey) {
		return model.GetRandomSatisfiedChannel(group, name, retry, filters)
	}
	if prior := ModelPoolTrial(c); prior != nil {
		prior.Release()
		c.Set(poolTrialKey, nil)
	}
	var used []int
	for _, s := range c.GetStringSlice("use_channel") {
		if id, err := strconv.Atoi(s); err == nil {
			used = append(used, id)
		}
	}
	var reason string
	var trial *perfmetrics.RecoveryTrial
	var eligible []model.RouteCandidate
	var scope inventoryKey
	var view *poolInventory
	if watch {
		scope, view = inventoryFor(c, key, false)
	}
	ch, err := model.SelectSatisfiedChannel(group, name, retry, filters, func(candidates []model.RouteCandidate) map[int]bool {
		eligible = candidates
		if !active {
			if !c.GetBool(poolSelectedKey) {
				return nil
			}
			// A static backup group still shares this request's exclusion list.
			keep := make(map[int]bool, len(candidates))
			for _, candidate := range candidates {
				if !slices.Contains(used, candidate.ID) {
					keep[candidate.ID] = true
				}
			}
			reason = "exclude_attempted"
			return keep
		}
		var keep map[int]bool
		keep, reason, trial = perfmetrics.RankChannels(key, used, candidates)
		return keep
	})
	watchedPools.publish(scope, view, eligible, err)
	if err != nil || ch == nil {
		trial.Release()
	} else if active {
		c.Set(poolSelectedKey, true)
		c.Set(poolTrialKey, trial)
	}
	if reason != "" {
		event := PolicyEvent{Group: group, Decision: PolicyDecision{Action: "select", Source: "model_pool", Reason: reason}}
		if ch != nil {
			event.ChannelID = ch.Id
		} else {
			event.Decision.Action = "skip"
		}
		RequestPolicy(c).AddEvent(event)
	}
	return ch, err
}
